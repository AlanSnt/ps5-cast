package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// meters builds what OBS reports every 50 ms for listen: quiet, except for
// the claps heard by the PC mic at micClaps and from the PS5 at ps5Claps.
func meters(listen time.Duration, micClaps, ps5Claps []time.Duration) []levelSample {
	loudAt := func(claps []time.Duration, at time.Duration) float64 {
		for _, clap := range claps {
			if at >= clap && at < clap+100*time.Millisecond { // a clap rings for two reports
				return 0.8
			}
		}
		return 0.01 // room noise
	}
	var samples []levelSample
	for at := time.Duration(0); at < listen; at += meterEvery {
		samples = append(samples, levelSample{at: at, mic: loudAt(micClaps, at), ps5: loudAt(ps5Claps, at)})
	}
	return samples
}

func ms(values ...int) []time.Duration {
	var durations []time.Duration
	for _, v := range values {
		durations = append(durations, time.Duration(v)*time.Millisecond)
	}
	return durations
}

func TestMeasureLatencyFromThreeClaps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mic, ps5 []time.Duration
		want     time.Duration
	}{
		{"short delay", ms(1000, 3000, 5000), ms(1800, 3800, 5800), 800 * time.Millisecond},
		{"longer than the gap between claps", ms(1000, 3000, 5000), ms(3500, 5500, 7500), 2500 * time.Millisecond},
		{"one PS5 report a sample early", ms(1000, 3000, 5000), ms(1800, 3750, 5800), 800 * time.Millisecond},
		{"two claps are enough", ms(1000, 3000), ms(1800, 3800), 800 * time.Millisecond},
	} {
		got, err := measureLatency(meters(10*time.Second, tc.mic, tc.ps5))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if got != tc.want {
			t.Errorf("%s: latency = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// In a quiet room, a faint sound (a cough, a click) is not a clap.
func TestMeasureLatencyIgnoresAFaintSound(t *testing.T) {
	samples := meters(10*time.Second, ms(1000, 3000, 5000), ms(1800, 3800, 5800))
	samples[10].mic = 0.06 // at 500 ms, six times the room noise
	if got, err := measureLatency(samples); err != nil || got != 800*time.Millisecond {
		t.Errorf("latency = %s, %v; want 800ms", got, err)
	}
}

// Game sound left on raises the floor: a clap still stands out of it.
func TestMeasureLatencyOverAMediumFloor(t *testing.T) {
	samples := meters(10*time.Second, ms(1000, 3000, 5000), ms(1800, 3800, 5800))
	for i := range samples {
		samples[i].ps5 = max(samples[i].ps5, 0.15)
	}
	if got, err := measureLatency(samples); err != nil || got != 800*time.Millisecond {
		t.Errorf("latency = %s, %v; want 800ms", got, err)
	}
}

func TestMeasureLatencyFailsClearly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mic, ps5 []time.Duration
		want     error
	}{
		{"nothing heard on the PC", nil, ms(1800, 3800, 5800), errNoClapOnPC},
		{"nothing heard from the PS5 (its mic off)", ms(1000, 3000, 5000), nil, errNoClapFromPS5},
		{"a single clap", ms(1000), ms(1800), errTooFewClaps},
		{"claps that do not line up", ms(1000, 3000, 5000), ms(1200, 4500, 5300), errClapsDisagree},
		{"the PS5 hears them more than 3 s later", ms(1000, 3000, 5000), ms(4500, 6500, 8500), errNoClapFromPS5},
		{"a PS5 clap lost on the way", ms(1000, 3000, 5000), ms(3800, 5800), errClapCountsDiffer},
		{"a clap during the countdown, heard only from the PS5", ms(1500, 3500, 5500), ms(2000, 4000, 6000, 8000), errClapCountsDiffer},
		{"the PS5 not later than the PC", ms(1000, 3000, 5000), ms(1000, 3000, 5000), errNoClapFromPS5},
	} {
		if _, err := measureLatency(meters(10*time.Second, tc.mic, tc.ps5)); !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// ps5cast listens to OBS's sound levels only while it calibrates: the loudest
// PC microphone and the PS5 source, by their peak before OBS's volume fader.
func TestListenToMetersReadsTheMicsAndThePS5(t *testing.T) {
	levels := func(peak float64) [][]float64 { return [][]float64{{0, 0, peak}, {0, 0, peak / 2}} }
	obs := &fakeOBS{
		reidentified: make(chan int, 2),
		answers: map[string]any{"GetInputList": map[string]any{"inputs": []map[string]any{
			{"inputName": "Mic/Aux", "inputKind": "wasapi_input_capture"},
			{"inputName": "Headset", "inputKind": "coreaudio_input_capture"},
			{"inputName": "Desktop Audio", "inputKind": "wasapi_output_capture"},
			{"inputName": obsSourceName, "inputKind": obsSourceKind},
		}}},
		meters: [][]obsMeter{
			{{"Mic/Aux", levels(0.2)}, {"Headset", levels(0.5)}, {"Desktop Audio", levels(0.9)}, {obsSourceName, levels(0.3)}},
			{{"Mic/Aux", levels(0.1)}}, // a source that is not active is not reported
		},
	}
	client, err := dialOBS(context.Background(), startFakeOBS(t, obs), "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	samples, err := listenToMeters(context.Background(), client, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}

	if len(samples) != 2 {
		t.Fatalf("got %d samples, want 2: %v", len(samples), samples)
	}
	if samples[0].mic != 0.5 || samples[0].ps5 != 0.3 || samples[1].mic != 0.1 || samples[1].ps5 != 0 {
		t.Errorf("samples = %+v, want mic 0.5 then 0.1, PS5 0.3 then 0", samples)
	}
	if samples[1].at <= samples[0].at {
		t.Errorf("the samples are not in time order: %+v", samples)
	}
	for _, want := range []int{obsVolumeMeters, 0} {
		if got := <-obs.reidentified; got != want {
			t.Errorf("subscribed to %b, want %b (on, then off)", got, want)
		}
	}
}

func TestListenToMetersWithoutAMicrophone(t *testing.T) {
	obs := &fakeOBS{answers: map[string]any{"GetInputList": map[string]any{"inputs": []map[string]any{
		{"inputName": obsSourceName, "inputKind": obsSourceKind},
	}}}}
	client, err := dialOBS(context.Background(), startFakeOBS(t, obs), "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := listenToMeters(context.Background(), client, time.Millisecond); !errors.Is(err, errNoMicInOBS) {
		t.Errorf("error = %v, want %v", err, errNoMicInOBS)
	}
}

// fastCalibration makes a calibrator that counts down and listens at once,
// measures with measure, and saves into a fresh folder.
func fastCalibration(t *testing.T, measure func(context.Context, *obsClient) (time.Duration, error)) (*calibrator, string) {
	t.Helper()
	previous := calibrationCountdown
	calibrationCountdown = 0
	t.Cleanup(func() { calibrationCountdown = previous })
	consoleDuring(t)
	dir := t.TempDir()
	c := &calibrator{configDir: dir, streamBuffer: time.Second, measure: measure}
	// A calibration still running when the test ends would write into the
	// folder while it is removed: it is waited for first.
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for c.isRunning() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	})
	return c, dir
}

func waitFor(t *testing.T, c *calibrator, state string) calibrationStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if status := c.status(); status.State == state {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("calibration state = %+v, want %s", c.status(), state)
	return calibrationStatus{}
}

func (c *calibrator) hasOBS() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.obs != nil
}

func (c *calibrator) isRunning() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.running
}

func connectedCalibrator(t *testing.T, c *calibrator, apply func(context.Context, syncDelay) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go c.connected(ctx, &obsClient{closed: make(chan struct{})}, apply)
	deadline := time.Now().Add(5 * time.Second)
	for !c.hasOBS() {
		if time.Now().After(deadline) {
			t.Fatal("the calibrator never saw OBS connected")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.start(); err != nil {
		t.Fatal(err)
	}
}

func TestCalibrationSavesTheMeasuredLatency(t *testing.T) {
	c, dir := fastCalibration(t, func(context.Context, *obsClient) (time.Duration, error) { return 790 * time.Millisecond, nil })
	connectedCalibrator(t, c, nil)

	status := waitFor(t, c, "done")
	if status.LatencyMs != 790 {
		t.Errorf("status = %+v, want 790 ms", status)
	}
	if delay := c.syncDelay(); delay != (syncDelay{Ms: 790, Measured: true}) {
		t.Errorf("sync delay = %+v, want the measured 790 ms", delay)
	}
	if saved, ok := loadLatency(dir); !ok || saved.StreamBufferMs == nil || *saved.StreamBufferMs != 1000 {
		t.Errorf("saved = %+v, want the stream buffer it was measured with", saved)
	}
}

func TestCalibrationFailureKeepsTheSavedLatency(t *testing.T) {
	c, dir := fastCalibration(t, func(context.Context, *obsClient) (time.Duration, error) { return 0, errNoClapFromPS5 })
	if err := saveLatency(dir, 650*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	connectedCalibrator(t, c, nil)

	status := waitFor(t, c, "failed")
	if status.Message != errNoClapFromPS5.Error() {
		t.Errorf("message = %q, want the reason", status.Message)
	}
	if delay := c.syncDelay(); delay.Ms != 650 {
		t.Errorf("sync delay = %+v, want the earlier 650 ms kept", delay)
	}
}

func TestCalibrationNeedsOBSAndRunsOnce(t *testing.T) {
	release := make(chan struct{})
	c, _ := fastCalibration(t, func(context.Context, *obsClient) (time.Duration, error) { <-release; return time.Second, nil })
	if err := c.start(); err != errCalibrationNoOBS {
		t.Errorf("without OBS: error = %v, want %v", err, errCalibrationNoOBS)
	}
	if status := c.status(); status.State != "failed" || status.Message != errCalibrationNoOBS.Error() {
		t.Errorf("without OBS: status = %+v, want the reason shown", status)
	}

	connectedCalibrator(t, c, nil)
	if err := c.start(); err != errCalibrationRunning {
		t.Errorf("while running: error = %v, want %v", err, errCalibrationRunning)
	}
	close(release)
	waitFor(t, c, "done")
	if err := c.start(); err != nil {
		t.Errorf("after one: error = %v, want a new calibration", err)
	}
}

func TestLatencyFileWithoutOrWithGarbage(t *testing.T) {
	dir := t.TempDir()
	if _, ok := loadLatency(dir); ok {
		t.Error("a latency was read from a folder without one")
	}
	if err := saveLatency(dir, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	path := latencyPath(dir)
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadLatency(dir); ok {
		t.Error("a latency was read from a broken file")
	}
}

// Without a calibration, the delay is estimated from the stream buffer.
func TestSyncDelayIsEstimatedWithoutACalibration(t *testing.T) {
	c := &calibrator{configDir: t.TempDir(), streamBuffer: 2 * time.Second}
	want := syncDelay{Ms: (2*time.Second + estimatedBeyondBuffer).Milliseconds()}
	if got := c.syncDelay(); got != want {
		t.Errorf("sync delay = %+v, want %+v", got, want)
	}
}

// A calibration includes the stream buffer of its time: started with another
// -stream-buffer, ps5cast moves the measure by the difference.
func TestSyncDelayFollowsTheStreamBuffer(t *testing.T) {
	dir := t.TempDir()
	if err := saveLatency(dir, 1800*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	for buffer, want := range map[time.Duration]int64{time.Second: 1800, 3 * time.Second: 3800, 500 * time.Millisecond: 1300} {
		c := &calibrator{configDir: dir, streamBuffer: buffer}
		if got := c.syncDelay(); got != (syncDelay{Ms: want, Measured: true}) {
			t.Errorf("buffer %s: sync delay = %+v, want %d ms measured", buffer, got, want)
		}
	}
}

func TestCalibrationStatusShowsTheSyncDelay(t *testing.T) {
	c := &calibrator{configDir: t.TempDir(), streamBuffer: time.Second}
	if got := c.status().Delay; got != c.syncDelay() || got.Ms == 0 {
		t.Errorf("status delay = %+v, want %+v", got, c.syncDelay())
	}
}

// A calibration saved without its stream buffer counts as made with the
// current one.
func TestSyncDelayFromAnOlderFile(t *testing.T) {
	dir := t.TempDir()
	if err := saveLatency(dir, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(latencyPath(dir), []byte(`{"latencyMs":1700}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &calibrator{configDir: dir, streamBuffer: 3 * time.Second}
	if got := c.syncDelay(); got != (syncDelay{Ms: 1700, Measured: true}) {
		t.Errorf("sync delay = %+v, want 1700 ms measured", got)
	}
}

// A measure that would give no delay at all (taken with a buffer OBS did not
// go through, say) falls back to the estimate.
func TestSyncDelayNeverZeroOrLess(t *testing.T) {
	dir := t.TempDir()
	if err := saveLatency(dir, 300*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	c := &calibrator{configDir: dir, streamBuffer: 200 * time.Millisecond}
	want := syncDelay{Ms: (200*time.Millisecond + estimatedBeyondBuffer).Milliseconds()}
	if got := c.syncDelay(); got != want {
		t.Errorf("sync delay = %+v, want the estimate %+v", got, want)
	}
}

// Without a settings folder, nothing is saved, so nothing is read either: not
// a latency.json lying in the current folder.
func TestSyncDelayWithoutASettingsFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := saveLatency(".", time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := (&calibrator{streamBuffer: time.Second}).syncDelay(); got.Measured {
		t.Errorf("sync delay = %+v, read from the current folder", got)
	}
}

// A buffer below a millisecond saves 0, which is not "unknown"; a negative
// one is not a buffer.
func TestSavedStreamBufferZeroOrNegative(t *testing.T) {
	dir := t.TempDir()
	if err := saveLatency(dir, 1500*time.Millisecond, 500*time.Microsecond); err != nil {
		t.Fatal(err)
	}
	c := &calibrator{configDir: dir, streamBuffer: 3 * time.Second}
	if got := c.syncDelay(); got != (syncDelay{Ms: 4500, Measured: true}) {
		t.Errorf("saved with a 0 ms buffer: sync delay = %+v, want 4500 ms measured", got)
	}

	if err := os.WriteFile(latencyPath(dir), []byte(`{"latencyMs":1500,"streamBufferMs":-1000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := c.syncDelay(); got.Measured {
		t.Errorf("a negative saved buffer was used: %+v", got)
	}
}

// A calibration that succeeds is applied to OBS at once; one that fails
// leaves OBS as it was.
func TestCalibrationAppliesItsResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		measure time.Duration
		err     error
		want    []int64
	}{
		{"success", 790 * time.Millisecond, nil, []int64{790}},
		{"failure", 0, errNoClapOnPC, nil},
	} {
		c, _ := fastCalibration(t, func(context.Context, *obsClient) (time.Duration, error) { return tc.measure, tc.err })
		applied := make(chan int64, 1)
		connectedCalibrator(t, c, func(_ context.Context, delay syncDelay) error { applied <- delay.Ms; return nil })
		waitFor(t, c, map[bool]string{true: "done", false: "failed"}[tc.err == nil])

		var got []int64
		select {
		case ms := <-applied:
			got = append(got, ms)
		case <-time.After(100 * time.Millisecond):
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: applied %v, want %v", tc.name, got, tc.want)
		}
	}
}

// When OBS refuses part of the new delay, the page says so.
func TestCalibrationSaysWhenOBSRefusedTheDelay(t *testing.T) {
	c, _ := fastCalibration(t, func(context.Context, *obsClient) (time.Duration, error) { return time.Second, nil })
	connectedCalibrator(t, c, func(context.Context, syncDelay) error { return errors.New("Mic/Aux refused") })

	if status := waitFor(t, c, "done"); !strings.Contains(status.Message, "Mic/Aux refused") {
		t.Errorf("message = %q, want OBS's refusal", status.Message)
	}
}
