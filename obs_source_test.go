package main

import (
	"context"
	"reflect"
	"testing"
)

// fakeScenes is the part of OBS the PS5 source touches: inputs and the scene
// they were created in.
type fakeScenes struct {
	current map[string]any            // GetCurrentProgramScene's answer
	inputs  map[string]map[string]any // name → settings
	sceneOf map[string]string         // name → scene it was created in
	creates int
}

func (f *fakeScenes) handle(request obsRequest) (any, int) {
	data, _ := request.RequestData.(map[string]any)
	switch request.RequestType {
	case "GetCurrentProgramScene":
		return f.current, 100
	case "SetInputSettings":
		name := data["inputName"].(string)
		settings, found := f.inputs[name]
		if !found {
			return nil, obsResourceNotFound
		}
		if data["overlay"] == false {
			clear(settings) // OBS resets the input to its defaults first
		}
		for key, value := range data["inputSettings"].(map[string]any) {
			settings[key] = value
		}
		return nil, 100
	case "CreateInput":
		name := data["inputName"].(string)
		if data["inputKind"] != "ffmpeg_source" {
			return nil, 400
		}
		f.inputs[name] = data["inputSettings"].(map[string]any)
		f.sceneOf[name] = data["sceneName"].(string)
		f.creates++
		return map[string]any{"inputUuid": "u", "sceneItemId": 1}, 100
	}
	return nil, 204
}

func scenesClient(t *testing.T, scenes *fakeScenes) *obsClient {
	t.Helper()
	if scenes.inputs == nil {
		scenes.inputs, scenes.sceneOf = map[string]map[string]any{}, map[string]string{}
	}
	client, err := dialOBS(context.Background(), startFakeOBS(t, &fakeOBS{handle: scenes.handle}), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

const testStreamURL = "http://127.0.0.1:8080/stream.flv"

func wantSourceSettings(t *testing.T, got map[string]any) {
	t.Helper()
	want := map[string]any{
		"is_local_file":       false,
		"input":               testStreamURL,
		"reconnect_delay_sec": float64(1),
		"buffering_mb":        float64(0),
		"hw_decode":           true,
		"restart_on_activate": false,
		"close_when_inactive": false,
	}
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			t.Errorf("setting %s = %v, want %v", key, got[key], value)
		}
	}
}

func TestPS5SourceIsCreatedInTheCurrentScene(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{"sceneName": "Gaming", "currentProgramSceneName": "Gaming"}}
	client := scenesClient(t, scenes)

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err != nil {
		t.Fatal(err)
	}

	if scenes.sceneOf[obsSourceName] != "Gaming" {
		t.Fatalf("the source was created in %q, want the current scene", scenes.sceneOf[obsSourceName])
	}
	wantSourceSettings(t, scenes.inputs[obsSourceName])
}

// Older obs-websocket versions only give the scene's name under its old key.
func TestPS5SourceWithAnOlderOBS(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{"currentProgramSceneName": "Old"}}
	client := scenesClient(t, scenes)

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err != nil {
		t.Fatal(err)
	}
	if scenes.sceneOf[obsSourceName] != "Old" {
		t.Errorf("the source was created in %q, want Old", scenes.sceneOf[obsSourceName])
	}
}

// At every connection: the existing source is pointed at the stream again,
// never created twice, and the user's own settings on it stay.
func TestPS5SourceIsUpdatedNotDuplicated(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{"sceneName": "Gaming"}}
	client := scenesClient(t, scenes)
	scenes.inputs[obsSourceName] = map[string]any{"input": "http://old:8080/live.flv", "color_range": float64(2)}

	for range 2 {
		if err := setUpPS5Source(context.Background(), client, testStreamURL); err != nil {
			t.Fatal(err)
		}
	}

	if scenes.creates != 0 {
		t.Errorf("the source was created %d times, want 0", scenes.creates)
	}
	wantSourceSettings(t, scenes.inputs[obsSourceName])
	if scenes.inputs[obsSourceName]["color_range"] != float64(2) {
		t.Error("the user's own setting was reset")
	}
}

func TestPS5SourceReportsOBSErrors(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{}} // no scene name: OBS in studio mode transition, say
	client := scenesClient(t, scenes)

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err == nil {
		t.Error("no error without a scene to create the source in")
	}
}

// Only a missing source is created: another failure (the input exists but is
// not a media source, say) is reported, and nothing is created.
func TestPS5SourceIsNotCreatedOnAnotherFailure(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{"sceneName": "Gaming"}, inputs: map[string]map[string]any{}, sceneOf: map[string]string{}}
	handle := scenes.handle
	fail := &fakeOBS{handle: func(request obsRequest) (any, int) {
		if request.RequestType == "SetInputSettings" {
			return nil, 400
		}
		return handle(request)
	}}
	client, err := dialOBS(context.Background(), startFakeOBS(t, fail), "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err == nil {
		t.Error("no error when OBS refused the settings")
	}
	if scenes.creates != 0 {
		t.Errorf("the source was created %d times, want 0", scenes.creates)
	}
}

func TestOBSGetsTheStreamAtAnAddressItCanReach(t *testing.T) {
	const local, lan = "http://localhost:8080", "http://192.168.1.20:8080"
	for _, tc := range []struct{ option, local, lan, want string }{
		{"auto", local, lan, "http://127.0.0.1:8080/stream.flv"},
		{"192.168.1.30:4455", local, lan, lan + "/stream.flv"},
		{"192.168.1.30:4455", "http://127.0.0.1:8080", "", "http://127.0.0.1:8080/stream.flv"}, // loopback only: nothing better to give
		{"auto", "", "", ""}, // -http off
	} {
		if got := obsStreamURL(tc.option, tc.local, tc.lan); got != tc.want {
			t.Errorf("-obs %s, local %q, lan %q: URL = %q, want %q", tc.option, tc.local, tc.lan, got, tc.want)
		}
	}
}
