package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"
)

const (
	obsDelayFilterName = "ps5cast sync"
	obsDelayFilterKind = "async_delay_filter" // "Video Delay (Async)": up to 20 s
)

// webcamKinds are the OBS input kinds that capture a camera.
var webcamKinds = []string{"dshow_input", "macos-avcapture", "macos-avcapture-fast", "av_capture_input", "av_capture_input_v2", "v4l2_input"}

type obsInput struct {
	InputName string `json:"inputName"`
	InputKind string `json:"inputKind"`
}

func obsInputs(ctx context.Context, obs *obsClient) ([]obsInput, error) {
	var list struct {
		Inputs []obsInput `json:"inputs"`
	}
	err := obs.call(ctx, "GetInputList", nil, &list)
	return list.Inputs, err
}

// applySyncDelay delays every microphone and webcam in OBS by delay, so that
// they stay in step with the PS5, which reaches OBS that much later. One input
// OBS refuses does not keep the others from it.
func applySyncDelay(ctx context.Context, obs *obsClient, delay time.Duration) error {
	inputs, err := obsInputs(ctx, obs)
	if err != nil {
		return err
	}
	ms := delay.Milliseconds()
	var failures []error
	for _, input := range inputs {
		switch {
		case slices.Contains(micKinds, input.InputKind):
			offset := map[string]any{"inputName": input.InputName, "inputAudioSyncOffset": ms}
			failures = append(failures, obs.call(ctx, "SetInputAudioSyncOffset", offset, nil))
		case slices.Contains(webcamKinds, input.InputKind):
			failures = append(failures, delayVideo(ctx, obs, input.InputName, ms))
		}
	}
	return errors.Join(failures...)
}

// delayVideo sets ps5cast's video delay filter on a webcam, adding it the
// first time. Its sound, if any, is delayed with it.
func delayVideo(ctx context.Context, obs *obsClient, source string, ms int64) error {
	settings := map[string]any{"delay_ms": ms}
	var existing struct {
		FilterKind string `json:"filterKind"`
	}
	err := obs.call(ctx, "GetSourceFilter", map[string]any{"sourceName": source, "filterName": obsDelayFilterName}, &existing)
	var failed *obsRequestError
	switch {
	case errors.As(err, &failed) && failed.code == obsResourceNotFound:
		create := map[string]any{"sourceName": source, "filterName": obsDelayFilterName, "filterKind": obsDelayFilterKind, "filterSettings": settings}
		return obs.call(ctx, "CreateSourceFilter", create, nil)
	case err != nil:
		return err
	case existing.FilterKind != obsDelayFilterKind:
		return fmt.Errorf("%q already has a %s filter named %q: rename it so that ps5cast can add its own", source, existing.FilterKind, obsDelayFilterName)
	}
	update := map[string]any{"sourceName": source, "filterName": obsDelayFilterName, "filterSettings": settings} // merged into its other settings
	return obs.call(ctx, "SetSourceFilterSettings", update, nil)
}

// syncOBS applies delay to OBS and says so in the console.
func syncOBS(ctx context.Context, obs *obsClient, delay syncDelay) {
	duration := time.Duration(delay.Ms) * time.Millisecond
	if err := applySyncDelay(ctx, obs, duration); err != nil {
		log.Printf("OBS: not every microphone and webcam could be delayed: %v", err)
		return
	}
	log.Printf("OBS: microphones and webcams delayed by %s", delay)
}
