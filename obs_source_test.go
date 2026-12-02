package main

import (
	"cmp"
	"context"
	"reflect"
	"strings"
	"testing"
)

// fakeScenes is the part of OBS the PS5 source touches: inputs and the scene
// they were created in.
type fakeScenes struct {
	studio  bool                      // studio mode on: preview differs from program
	kinds   map[string]string         // name → inputKind, ffmpeg_source when unset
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
	case "GetStudioModeEnabled":
		return map[string]any{"studioModeEnabled": f.studio}, 100
	case "GetCurrentPreviewScene":
		if !f.studio {
			return nil, 506 // StudioModeNotActive
		}
		return map[string]any{"sceneName": "Preview", "currentPreviewSceneName": "Preview"}, 100
	case "GetInputSettings":
		name := data["inputName"].(string)
		settings, found := f.inputs[name]
		if !found {
			return nil, obsResourceNotFound
		}
		return map[string]any{"inputSettings": settings, "inputKind": cmp.Or(f.kinds[name], "ffmpeg_source")}, 100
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
		scenes.inputs, scenes.sceneOf, scenes.kinds = map[string]map[string]any{}, map[string]string{}, map[string]string{}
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
	if scenes.inputs[obsSourceName]["hw_decode"] != true {
		t.Error("a new source does not decode on the GPU")
	}
}

// In Studio Mode, the program scene is on air: the source goes to the preview.
func TestPS5SourceGoesToThePreviewInStudioMode(t *testing.T) {
	scenes := &fakeScenes{studio: true, current: map[string]any{"sceneName": "Live"}}
	client := scenesClient(t, scenes)

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err != nil {
		t.Fatal(err)
	}
	if scenes.sceneOf[obsSourceName] != "Preview" {
		t.Errorf("the source was created in %q, want the preview scene", scenes.sceneOf[obsSourceName])
	}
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
	scenes.inputs[obsSourceName] = map[string]any{"input": "http://old:8080/live.flv", "color_range": float64(2), "hw_decode": false}

	for range 2 {
		if err := setUpPS5Source(context.Background(), client, testStreamURL); err != nil {
			t.Fatal(err)
		}
	}

	if scenes.creates != 0 {
		t.Errorf("the source was created %d times, want 0", scenes.creates)
	}
	wantSourceSettings(t, scenes.inputs[obsSourceName])
	if scenes.inputs[obsSourceName]["color_range"] != float64(2) || scenes.inputs[obsSourceName]["hw_decode"] != false {
		t.Errorf("the user's own settings were changed: %v", scenes.inputs[obsSourceName])
	}
}

func TestPS5SourceReportsOBSErrors(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{}} // no scene name: OBS in studio mode transition, say
	client := scenesClient(t, scenes)

	if err := setUpPS5Source(context.Background(), client, testStreamURL); err == nil {
		t.Error("no error without a scene to create the source in")
	}
}

// A source of another kind already has the name: it is reported and left
// alone, since OBS would take Media Source settings into it without a word.
func TestPS5SourceOfAnotherKindIsReported(t *testing.T) {
	scenes := &fakeScenes{current: map[string]any{"sceneName": "Gaming"}}
	client := scenesClient(t, scenes)
	scenes.inputs[obsSourceName] = map[string]any{"url": "https://example.com"}
	scenes.kinds[obsSourceName] = "browser_source"

	err := setUpPS5Source(context.Background(), client, testStreamURL)
	if err == nil || !strings.Contains(err.Error(), "browser_source") {
		t.Errorf("error = %v, want one naming the other kind", err)
	}
	if scenes.creates != 0 || scenes.inputs[obsSourceName]["input"] != nil {
		t.Errorf("the other source was changed or a source created: %v", scenes.inputs[obsSourceName])
	}
}

func TestOBSGetsTheStreamAtAnAddressItCanReach(t *testing.T) {
	const local, lan = "http://localhost:8080", "http://192.168.1.20:8080"
	for _, tc := range []struct{ option, local, lan, want string }{
		{"auto", local, lan, "http://127.0.0.1:8080/stream.flv"},
		{"192.168.1.30:4455", local, lan, lan + "/stream.flv"},
		{"192.168.1.30:4455", "http://127.0.0.1:8080", "", ""}, // loopback only: the other PC cannot reach it
		{"127.0.0.1:4455", local, lan, "http://127.0.0.1:8080/stream.flv"},
		{"localhost:4460", local, lan, "http://127.0.0.1:8080/stream.flv"},
		{"auto", "", "", ""}, // -http off
	} {
		if got := obsStreamURL(tc.option, tc.local, tc.lan); got != tc.want {
			t.Errorf("-obs %s, local %q, lan %q: URL = %q, want %q", tc.option, tc.local, tc.lan, got, tc.want)
		}
	}
}
