package main

import (
	"context"
	"testing"
	"time"
)

// fakeSync is the part of OBS the sync touches: inputs, their audio sync
// offsets, and the filters on them.
type fakeSync struct {
	inputs  map[string]string                    // name → kind
	offsets map[string]float64                   // name → ms
	filters map[string]map[string]map[string]any // source → filter → kind and settings
	creates int
	refuse  string // an input whose offset OBS refuses
}

func (f *fakeSync) handle(request obsRequest) (any, int) {
	data, _ := request.RequestData.(map[string]any)
	switch request.RequestType {
	case "GetInputList":
		var list []map[string]any
		for name, kind := range f.inputs {
			list = append(list, map[string]any{"inputName": name, "inputKind": kind})
		}
		return map[string]any{"inputs": list}, 100
	case "SetInputAudioSyncOffset":
		name := data["inputName"].(string)
		if name == f.refuse {
			return nil, 400
		}
		f.offsets[name] = data["inputAudioSyncOffset"].(float64)
		return nil, 100
	case "GetSourceFilter":
		filter, found := f.filters[data["sourceName"].(string)][data["filterName"].(string)]
		if !found {
			return nil, obsResourceNotFound
		}
		return map[string]any{"filterKind": filter["kind"], "filterSettings": filter["settings"]}, 100
	case "CreateSourceFilter":
		source := data["sourceName"].(string)
		if f.filters[source] == nil {
			f.filters[source] = map[string]map[string]any{}
		}
		f.filters[source][data["filterName"].(string)] = map[string]any{"kind": data["filterKind"], "settings": data["filterSettings"]}
		f.creates++
		return nil, 100
	case "SetSourceFilterSettings":
		filter, found := f.filters[data["sourceName"].(string)][data["filterName"].(string)]
		if !found {
			return nil, obsResourceNotFound
		}
		settings := filter["settings"].(map[string]any)
		for key, value := range data["filterSettings"].(map[string]any) {
			settings[key] = value
		}
		return nil, 100
	}
	return nil, 204
}

func syncClient(t *testing.T, sync *fakeSync) *obsClient {
	t.Helper()
	sync.offsets, sync.filters = map[string]float64{}, map[string]map[string]map[string]any{}
	client, err := dialOBS(context.Background(), startFakeOBS(t, &fakeOBS{handle: sync.handle}), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func studio() *fakeSync {
	return &fakeSync{inputs: map[string]string{
		"Mic/Aux":       "wasapi_input_capture",
		"Headset":       "coreaudio_input_capture",
		"Desktop Audio": "wasapi_output_capture",
		"Facecam":       "dshow_input",
		"Mac cam":       "macos-avcapture",
		obsSourceName:   obsSourceKind,
	}}
}

func TestSyncDelaysTheMicsAndWebcams(t *testing.T) {
	sync := studio()
	client := syncClient(t, sync)

	if err := applySyncDelay(context.Background(), client, 1400*time.Millisecond); err != nil {
		t.Fatal(err)
	}

	for _, mic := range []string{"Mic/Aux", "Headset"} {
		if sync.offsets[mic] != 1400 {
			t.Errorf("%s offset = %v, want 1400", mic, sync.offsets[mic])
		}
	}
	for _, other := range []string{"Desktop Audio", obsSourceName, "Facecam"} {
		if _, set := sync.offsets[other]; set {
			t.Errorf("%s got an audio sync offset", other)
		}
	}
	for _, cam := range []string{"Facecam", "Mac cam"} {
		filter := sync.filters[cam][obsDelayFilterName]
		if filter["kind"] != "async_delay_filter" || filter["settings"].(map[string]any)["delay_ms"] != float64(1400) {
			t.Errorf("%s filter = %v, want a 1400 ms video delay", cam, filter)
		}
	}
	if len(sync.filters[obsSourceName]) != 0 || len(sync.filters["Desktop Audio"]) != 0 {
		t.Error("a filter was put on something that is not a webcam")
	}
}

// At every connection and calibration: the filter is updated, never doubled.
func TestSyncDelayAgainUpdatesTheFilter(t *testing.T) {
	sync := studio()
	client := syncClient(t, sync)

	for _, delay := range []time.Duration{1400 * time.Millisecond, 900 * time.Millisecond} {
		if err := applySyncDelay(context.Background(), client, delay); err != nil {
			t.Fatal(err)
		}
	}

	if sync.creates != 2 { // one per webcam
		t.Errorf("filters created %d times, want 2", sync.creates)
	}
	if got := sync.filters["Facecam"][obsDelayFilterName]["settings"].(map[string]any)["delay_ms"]; got != float64(900) {
		t.Errorf("Facecam delay = %v, want the latest 900", got)
	}
	if sync.offsets["Mic/Aux"] != 900 {
		t.Errorf("Mic/Aux offset = %v, want the latest 900", sync.offsets["Mic/Aux"])
	}
}

// One input OBS refuses does not keep the others out of sync.
func TestSyncDelayGoesOnPastARefusal(t *testing.T) {
	sync := studio()
	sync.refuse = "Mic/Aux"
	client := syncClient(t, sync)

	err := applySyncDelay(context.Background(), client, time.Second)
	if err == nil {
		t.Error("no error although OBS refused Mic/Aux")
	}
	if sync.offsets["Headset"] != 1000 || sync.filters["Facecam"][obsDelayFilterName] == nil {
		t.Error("the other inputs were left out after one refusal")
	}
}

// A filter of another kind already has the name: it is reported, not changed.
func TestSyncDelayLeavesAnotherFilterAlone(t *testing.T) {
	sync := studio()
	client := syncClient(t, sync)
	sync.filters["Facecam"] = map[string]map[string]any{obsDelayFilterName: {"kind": "color_filter", "settings": map[string]any{"gamma": 0.5}}}

	if err := applySyncDelay(context.Background(), client, time.Second); err == nil {
		t.Error("no error for a filter of another kind with the name")
	}
	if _, changed := sync.filters["Facecam"][obsDelayFilterName]["settings"].(map[string]any)["delay_ms"]; changed {
		t.Error("the other filter was changed")
	}
}
