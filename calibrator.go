package main

import (
	"cmp"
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
	// to replace by the median of real calibrations (QA CAL-10).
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
	Delay       syncDelay `json:"delay"` // what the mic and webcam are delayed by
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
	configDir    string        // where the latency is saved
	streamBuffer time.Duration // of /stream.flv, part of the latency
	// measure replaces listening to OBS, in tests.
	measure func(context.Context, *obsClient) (time.Duration, error)

	mu      sync.Mutex
	obs     *obsClient // nil while OBS is not connected
	obsCtx  context.Context
	running bool
	current calibrationStatus
}

// connected lends the calibrator the OBS connection until ctx ends.
func (c *calibrator) connected(ctx context.Context, obs *obsClient) {
	c.mu.Lock()
	c.obs, c.obsCtx = obs, ctx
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
	go c.run(c.obsCtx, c.obs)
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
	saved, ok := loadLatency(c.configDir)
	if !ok {
		return syncDelay{Ms: (c.streamBuffer + estimatedBeyondBuffer).Milliseconds()}
	}
	bufferThen := cmp.Or(saved.StreamBufferMs, c.streamBuffer.Milliseconds())
	return syncDelay{Ms: saved.LatencyMs - bufferThen + c.streamBuffer.Milliseconds(), Measured: true}
}

func (c *calibrator) set(status calibrationStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = status
}

func (c *calibrator) run(ctx context.Context, obs *obsClient) {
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
	c.set(calibrationStatus{State: "done", LatencyMs: latency.Milliseconds()})
	log.Printf("Calibration: the PS5 reaches OBS %d ms after the PC microphone (saved)", latency.Milliseconds())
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
// buffer it was measured with.
type savedLatency struct {
	LatencyMs      int64     `json:"latencyMs"`
	StreamBufferMs int64     `json:"streamBufferMs"`
	MeasuredAt     time.Time `json:"measuredAt"`
}

func latencyPath(configDir string) string {
	return filepath.Join(configDir, "ps5cast", "latency.json")
}

func saveLatency(configDir string, latency, streamBuffer time.Duration) error {
	if configDir == "" {
		return errors.New("no settings folder to save the latency in")
	}
	data, err := json.Marshal(savedLatency{LatencyMs: latency.Milliseconds(), StreamBufferMs: streamBuffer.Milliseconds(), MeasuredAt: time.Now()})
	if err != nil {
		return err
	}
	path := latencyPath(configDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// loadLatency returns the last calibration, if any.
func loadLatency(configDir string) (savedLatency, bool) {
	data, err := os.ReadFile(latencyPath(configDir))
	var saved savedLatency
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.LatencyMs <= 0 {
		return savedLatency{}, false
	}
	return saved, true
}
