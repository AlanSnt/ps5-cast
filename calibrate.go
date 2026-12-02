package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

const (
	// meterEvery is how often OBS reports the sound levels (InputVolumeMeters).
	meterEvery = 50 * time.Millisecond
	// maxLatency is the longest the PS5's sound may take to reach OBS: a clap
	// heard later is not paired with the PC mic's.
	maxLatency = 3 * time.Second
	// clapLevel is the lowest peak (0 to 1) taken for a clap, and clapOverFloor
	// how many times louder than the usual level it must be.
	clapLevel     = 0.1
	clapOverFloor = 3
	// clapGap is the shortest time between two claps: one clap rings for a
	// few reports.
	clapGap = 500 * time.Millisecond
	// maxClapSpread is how much the delays of the claps may differ: about
	// three reports.
	maxClapSpread = 150 * time.Millisecond
)

var (
	errNoClapOnPC       = errors.New("no clap heard on the PC microphone")
	errNoClapFromPS5    = errors.New("no clap heard from the PS5 within 3 s: is the PS5 microphone on, and the PS5 source playing in OBS?")
	errTooFewClaps      = errors.New("only one clap heard on both sides: clap 3 times, 2 seconds apart")
	errNoMicInOBS       = errors.New("OBS has no microphone source (Audio Input Capture) to compare the PS5 with")
	errClapCountsDiffer = errors.New("a clap was heard on one side only: clap louder, 2 seconds apart, after the countdown")
	errClapsDisagree    = errors.New("the claps gave different delays: try again in a quieter room, without game sound")
)

// levelSample is one report of OBS's sound levels: the loudest PC microphone
// and the PS5 source, at a time since the calibration began.
type levelSample struct {
	at       time.Duration
	mic, ps5 float64
}

// measureLatency finds the claps heard by the PC microphone and, later, from
// the PS5, and returns how much later the PS5 hears them.
func measureLatency(samples []levelSample) (time.Duration, error) {
	mic := clapsIn(samples, func(s levelSample) float64 { return s.mic })
	ps5 := clapsIn(samples, func(s levelSample) float64 { return s.ps5 })
	switch {
	case len(mic) == 0:
		return 0, errNoClapOnPC
	case len(ps5) == 0:
		return 0, errNoClapFromPS5
	}

	switch {
	case len(mic) != len(ps5):
		return 0, errClapCountsDiffer // pairing them would shift every delay by a clap
	case len(mic) < 2:
		return 0, errTooFewClaps
	}
	delays := make([]time.Duration, len(mic))
	for i := range mic {
		delays[i] = ps5[i] - mic[i]
		if delays[i] <= 0 || delays[i] > maxLatency {
			return 0, errNoClapFromPS5
		}
	}
	slices.Sort(delays)
	if delays[len(delays)-1]-delays[0] > maxClapSpread {
		return 0, errClapsDisagree
	}
	return delays[len(delays)/2], nil
}

// clapsIn returns when a clap starts: a level well above the usual one, at
// least clapGap after the previous clap.
func clapsIn(samples []levelSample, level func(levelSample) float64) []time.Duration {
	levels := make([]float64, len(samples))
	for i, s := range samples {
		levels[i] = level(s)
	}
	threshold := max(clapLevel, clapOverFloor*median(levels))

	var claps []time.Duration
	for i, s := range samples {
		if levels[i] >= threshold && (len(claps) == 0 || s.at-claps[len(claps)-1] >= clapGap) {
			claps = append(claps, s.at)
		}
	}
	return claps
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	return sorted[len(sorted)/2]
}

// micKinds are the OBS input kinds that capture a microphone.
var micKinds = []string{"wasapi_input_capture", "coreaudio_input_capture", "pulse_input_capture", "alsa_input_capture"}

// obsMeter is one input in an InputVolumeMeters event. Each channel's levels
// are magnitude, peak, and peak before the input's volume fader.
type obsMeter struct {
	InputName      string      `json:"inputName"`
	InputLevelsMul [][]float64 `json:"inputLevelsMul"`
}

// listenToMeters records OBS's sound levels for listen: the loudest
// microphone and the PS5 source, by their peak before the volume fader, so
// that a muted or lowered source still counts.
func listenToMeters(ctx context.Context, obs *obsClient, listen time.Duration) ([]levelSample, error) {
	var list struct {
		Inputs []struct {
			InputName string `json:"inputName"`
			InputKind string `json:"inputKind"`
		} `json:"inputs"`
	}
	if err := obs.call(ctx, "GetInputList", nil, &list); err != nil {
		return nil, err
	}
	mics := map[string]bool{}
	for _, input := range list.Inputs {
		if slices.Contains(micKinds, input.InputKind) {
			mics[input.InputName] = true
		}
	}
	if len(mics) == 0 {
		return nil, errNoMicInOBS
	}

	for len(obs.events) > 0 {
		<-obs.events // left from an earlier calibration
	}
	if err := obs.subscribe(obsVolumeMeters); err != nil {
		return nil, err
	}
	defer obs.subscribe(0) // 20 events a second: only while calibrating
	start := time.Now()
	end := time.After(listen)
	var samples []levelSample
	for {
		select {
		case event := <-obs.events:
			if event.EventType == "InputVolumeMeters" {
				samples = append(samples, levelsOf(event.EventData, mics, time.Since(start)))
			}
		case <-end:
			return samples, nil
		case <-obs.done():
			return nil, errOBSGone
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func levelsOf(data json.RawMessage, mics map[string]bool, at time.Duration) levelSample {
	var meters struct {
		Inputs []obsMeter `json:"inputs"`
	}
	json.Unmarshal(data, &meters) // a malformed report reads as silence
	sample := levelSample{at: at}
	for _, input := range meters.Inputs {
		var peak float64
		for _, channel := range input.InputLevelsMul {
			if len(channel) == 3 {
				peak = max(peak, channel[2])
			}
		}
		switch {
		case mics[input.InputName]:
			sample.mic = max(sample.mic, peak)
		case input.InputName == obsSourceName:
			sample.ps5 = peak
		}
	}
	return sample
}
