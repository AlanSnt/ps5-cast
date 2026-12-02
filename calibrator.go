package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	// calibrationCountdown leaves the user time to get ready, and
	// calibrationListen time for three claps two seconds apart, heard up to
	// maxLatency later from the PS5.
	calibrationCountdown = 3 * time.Second
	calibrationListen    = 10 * time.Second

	// estimatedBeyondBuffer is how much later than the PC microphone the PS5
	// reaches OBS without a calibration, besides the stream buffer: the PS5's
	// capture and encoding, the network, OBS's media source. A first guess,
	// to replace by the median of real calibrations (QA DLY-6).
	estimatedBeyondBuffer = 400 * time.Millisecond

	errCalibrationNoOBS   = errors.New("OBS is not connected: the calibration compares the PC microphone in OBS with the PS5 source")
	errCalibrationRunning = errors.New("a calibration is already running")
)

// calibrationStatus is what the console and the web page show of the
// calibration.
type calibrationStatus struct {
	State       string    `json:"state"` // idle, countdown, listening, done or failed
	SecondsLeft int       `json:"secondsLeft,omitempty"`
	LatencyMs   int64     `json:"latencyMs"`
	Message     string    `json:"message,omitempty"`
	Delay       syncDelay `json:"delay"` // to delay the mic and webcam by
}

// syncDelay is how much later than the PC microphone the PS5 reaches OBS:
// measured by the last calibration, or estimated.
type syncDelay struct {
	Ms       int64 `json:"ms"`
	Measured bool  `json:"measured"`
}

func (d syncDelay) String() string {
	if d.Measured {
		return fmt.Sprintf("%d ms (measured)", d.Ms)
	}
	return fmt.Sprintf("%d ms (estimated: calibrate for a measure)", d.Ms)
}

// calibrator measures how late the PS5 reaches OBS, from claps, one
// calibration at a time, while OBS is connected.
type calibrator struct {
	configDir string // where the latency is saved; "" for nowhere
	// streamBuffer is the /stream.flv buffer when OBS reads the PS5 through
	// it, part of the latency; 0 otherwise.
	streamBuffer time.Duration
	// measure replaces listening to OBS, in tests.
	measure func(context.Context, *obsClient) (time.Duration, error)
	mu      sync.Mutex
	obs     *obsClient // nil while OBS is not connected
	obsCtx  context.Context
	apply   func(context.Context, syncDelay) error // hands a new result to OBS
	running bool
	current calibrationStatus
}

// connected lends the calibrator the OBS connection until ctx ends, with how
// to apply a new result to it (nil: leave OBS alone).
func (c *calibrator) connected(ctx context.Context, obs *obsClient, apply func(context.Context, syncDelay) error) {
	c.mu.Lock()
	c.obs, c.obsCtx, c.apply = obs, ctx, apply
	c.mu.Unlock()
	<-ctx.Done()
	c.mu.Lock()
	if c.obs == obs {
		c.obs = nil
	}
	c.mu.Unlock()
}

func (c *calibrator) start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.obs == nil:
		c.current = calibrationStatus{State: "failed", Message: errCalibrationNoOBS.Error()} // the page shows why
		return errCalibrationNoOBS
	case c.running:
		return errCalibrationRunning
	}
	c.running = true
	go c.run(c.obsCtx, c.obs, c.apply)
	return nil
}

func (c *calibrator) status() calibrationStatus {
	c.mu.Lock()
	status := c.current
	c.mu.Unlock()
	if status.State == "" {
		status.State = "idle"
	}
	status.Delay = c.syncDelay()
	return status
}

// syncDelay is the last calibration, moved by how much the stream buffer
// changed since, or an estimate without one.
func (c *calibrator) syncDelay() syncDelay {
	bufferNow := c.streamBuffer.Milliseconds()
	estimate := syncDelay{Ms: bufferNow + estimatedBeyondBuffer.Milliseconds()}
	saved, ok := loadLatency(c.configDir)
	if !ok {
		return estimate
	}
	bufferThen := bufferNow
	if saved.StreamBufferMs != nil {
		bufferThen = *saved.StreamBufferMs
	}
	measured := saved.LatencyMs - bufferThen + bufferNow
	if measured <= 0 { // measured through a buffer OBS no longer goes through
		return estimate
	}
	return syncDelay{Ms: measured, Measured: true}
}

func (c *calibrator) set(status calibrationStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = status
}

func (c *calibrator) run(ctx context.Context, obs *obsClient, apply func(context.Context, syncDelay) error) {
	defer func() {
		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
	}()
	log.Print("Calibration: turn the PS5 microphone on and the game sound off, then clap close to the PC microphone and the controller")
	for left := int(calibrationCountdown / time.Second); left > 0; left-- {
		c.set(calibrationStatus{State: "countdown", SecondsLeft: left})
		log.Printf("Calibration: clap in %d…", left)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			c.fail(errOBSGone)
			return
		}
	}
	c.set(calibrationStatus{State: "listening"})
	log.Print("Calibration: clap now, 3 times, 2 seconds apart")

	latency, err := c.listen(ctx, obs)
	if err == nil {
		err = saveLatency(c.configDir, latency, c.streamBuffer)
	}
	if err != nil {
		c.fail(err)
		return
	}
	log.Printf("Calibration: the PS5 reaches OBS %d ms after the PC microphone (saved)", latency.Milliseconds())
	done := calibrationStatus{State: "done", LatencyMs: latency.Milliseconds()}
	if apply != nil {
		if err := apply(ctx, c.syncDelay()); err != nil {
			done.Message = "not every microphone and webcam could be delayed in OBS: " + err.Error()
		}
	}
	c.set(done)
}

func (c *calibrator) listen(ctx context.Context, obs *obsClient) (time.Duration, error) {
	if c.measure != nil {
		return c.measure(ctx, obs)
	}
	samples, err := listenToMeters(ctx, obs, calibrationListen)
	if err != nil {
		return 0, err
	}
	return measureLatency(samples)
}

func (c *calibrator) fail(err error) {
	c.set(calibrationStatus{State: "failed", Message: err.Error()})
	log.Printf("Calibration failed: %v", err)
}

// savedLatency is the file the measured latency is kept in, with the stream
// buffer it was measured with (nil in a file saved before it was).
type savedLatency struct {
	LatencyMs      int64     `json:"latencyMs"`
	StreamBufferMs *int64    `json:"streamBufferMs"`
	MeasuredAt     time.Time `json:"measuredAt"`
}

func latencyPath(configDir string) string {
	return filepath.Join(configDir, "ps5cast", "latency.json")
}

func saveLatency(configDir string, latency, streamBuffer time.Duration) error {
	if configDir == "" {
		return errors.New("no settings folder to save the latency in")
	}
	bufferMs := streamBuffer.Milliseconds()
	data, err := json.Marshal(savedLatency{LatencyMs: latency.Milliseconds(), StreamBufferMs: &bufferMs, MeasuredAt: time.Now()})
	if err != nil {
		return err
	}
	path := latencyPath(configDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Written aside then renamed: the page reads the file while it polls.
	partial := path + ".partial"
	if err := os.WriteFile(partial, data, 0o644); err != nil {
		return err
	}
	return os.Rename(partial, path)
}

// loadLatency returns the last calibration, if any.
func loadLatency(configDir string) (savedLatency, bool) {
	if configDir == "" {
		return savedLatency{}, false // nothing can have been saved
	}
	data, err := os.ReadFile(latencyPath(configDir))
	var saved savedLatency
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.LatencyMs <= 0 {
		return savedLatency{}, false
	}
	if saved.StreamBufferMs != nil && *saved.StreamBufferMs < 0 {
		return savedLatency{}, false
	}
	return saved, true
}
