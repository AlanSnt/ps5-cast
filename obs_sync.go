package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

const (
	obsDelayFilterName = "ps5cast sync"
	obsDelayFilterKind = "async_delay_filter" // "Video Delay (Async)": up to 20 s
)

// webcamKinds are the OBS input kinds that capture a camera as async video,
// the only kind the Video Delay (Async) filter can hold back. The macOS
// "Video Capture Device (fast)" draws on the GPU and is not one of them.
var webcamKinds = []string{"dshow_input", "macos-avcapture", "av_capture_input", "av_capture_input_v2", "v4l2_input", "pipewire-camera-source"}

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

// obsSync delays the microphones and webcams of one OBS connection, and puts
// them back as the user had them when ps5cast quits: OBS keeps its settings,
// and a stream without ps5cast must not have a late voice.
type obsSync struct {
	obs *obsClient

	mu       sync.Mutex
	offsets  map[string]int64 // mic → its offset before ps5cast
	filtered map[string]bool  // webcams that have ps5cast's filter
}

func newOBSSync(obs *obsClient) *obsSync {
	return &obsSync{obs: obs, offsets: map[string]int64{}, filtered: map[string]bool{}}
}

// apply delays every microphone and webcam in OBS by delay, so that they stay
// in step with the PS5, which reaches OBS that much later. One input OBS
// refuses does not keep the others from it.
func (s *obsSync) apply(ctx context.Context, delay time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inputs, err := obsInputs(ctx, s.obs)
	if err != nil {
		return err
	}
	ms := delay.Milliseconds()
	var failures []error
	for _, input := range inputs {
		switch {
		case slices.Contains(micKinds, input.InputKind):
			failures = append(failures, s.delayAudio(ctx, input.InputName, ms))
		case slices.Contains(webcamKinds, input.InputKind):
			failures = append(failures, s.delayVideo(ctx, input.InputName, ms))
		}
	}
	return errors.Join(failures...)
}

func (s *obsSync) delayAudio(ctx context.Context, mic string, ms int64) error {
	if _, known := s.offsets[mic]; !known {
		var own struct {
			InputAudioSyncOffset int64 `json:"inputAudioSyncOffset"`
		}
		if err := s.obs.call(ctx, "GetInputAudioSyncOffset", map[string]any{"inputName": mic}, &own); err != nil {
			return err
		}
		s.offsets[mic] = own.InputAudioSyncOffset
	}
	return s.obs.call(ctx, "SetInputAudioSyncOffset", map[string]any{"inputName": mic, "inputAudioSyncOffset": ms}, nil)
}

// delayVideo sets ps5cast's video delay filter on a webcam, adding it the
// first time. Its sound, if any, is delayed with it.
func (s *obsSync) delayVideo(ctx context.Context, webcam string, ms int64) error {
	settings := map[string]any{"delay_ms": ms}
	var existing struct {
		FilterKind string `json:"filterKind"`
	}
	err := s.obs.call(ctx, "GetSourceFilter", map[string]any{"sourceName": webcam, "filterName": obsDelayFilterName}, &existing)
	var failed *obsRequestError
	switch {
	case errors.As(err, &failed) && failed.code == obsResourceNotFound:
		create := map[string]any{"sourceName": webcam, "filterName": obsDelayFilterName, "filterKind": obsDelayFilterKind, "filterSettings": settings}
		err = s.obs.call(ctx, "CreateSourceFilter", create, nil)
	case err != nil:
		return err
	case existing.FilterKind != obsDelayFilterKind:
		return fmt.Errorf("%q already has a %s filter named %q: rename it so that ps5cast can add its own", webcam, existing.FilterKind, obsDelayFilterName)
	default: // ps5cast's, from this run or an earlier one
		update := map[string]any{"sourceName": webcam, "filterName": obsDelayFilterName, "filterSettings": settings} // merged into its other settings
		err = s.obs.call(ctx, "SetSourceFilterSettings", update, nil)
	}
	if err == nil {
		s.filtered[webcam] = true
	}
	return err
}

// undo puts every microphone's own offset back and removes ps5cast's filters.
func (s *obsSync) undo(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var failures []error
	for mic, own := range s.offsets {
		failures = append(failures, s.obs.call(ctx, "SetInputAudioSyncOffset", map[string]any{"inputName": mic, "inputAudioSyncOffset": own}, nil))
	}
	for webcam := range s.filtered {
		failures = append(failures, s.obs.call(ctx, "RemoveSourceFilter", map[string]any{"sourceName": webcam, "filterName": obsDelayFilterName}, nil))
	}
	return errors.Join(failures...)
}

// syncOBS applies delay to OBS and says so in the console.
func syncOBS(ctx context.Context, s *obsSync, delay syncDelay) error {
	duration := time.Duration(delay.Ms) * time.Millisecond
	err := s.apply(ctx, duration)
	if err != nil {
		log.Printf("OBS: microphones and webcams delayed by %s, except: %v", delay, err)
		return err
	}
	log.Printf("OBS: microphones and webcams delayed by %s", delay)
	return nil
}
