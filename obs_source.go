package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"strings"
)

const (
	obsSourceName = "PS5 (ps5cast)"
	obsSourceKind = "ffmpeg_source" // a Media Source
)

// ps5SourceSettings are the Media Source settings that keep the latency of
// /stream.flv constant in OBS: no extra buffering, a quick reconnection after
// the PS5 restarts its broadcast, and no restart when the scene changes.
// They are set again at every connection.
func ps5SourceSettings(streamURL string) map[string]any {
	return map[string]any{
		"is_local_file":       false,
		"input":               streamURL,
		"reconnect_delay_sec": 1,
		"buffering_mb":        0,
		"restart_on_activate": false,
		"close_when_inactive": false,
	}
}

// setUpPS5Source points the PS5 source at streamURL, creating it when OBS has
// none. The user's other settings on it, and where they put it, are left alone.
func setUpPS5Source(ctx context.Context, obs *obsClient, streamURL string) error {
	var existing struct {
		InputKind string `json:"inputKind"`
	}
	err := obs.call(ctx, "GetInputSettings", map[string]any{"inputName": obsSourceName}, &existing)
	var failed *obsRequestError
	switch {
	case errors.As(err, &failed) && failed.code == obsResourceNotFound:
		return createPS5Source(ctx, obs, streamURL)
	case err != nil:
		return err
	case existing.InputKind != obsSourceKind:
		return fmt.Errorf("OBS already has a %s named %q: rename it so that ps5cast can add its own", existing.InputKind, obsSourceName)
	}
	return obs.call(ctx, "SetInputSettings", map[string]any{"inputName": obsSourceName, "inputSettings": ps5SourceSettings(streamURL), "overlay": true}, nil)
}

func createPS5Source(ctx context.Context, obs *obsClient, streamURL string) error {
	scene, err := sceneBeingEdited(ctx, obs)
	if err != nil {
		return err
	}
	settings := ps5SourceSettings(streamURL)
	maps.Copy(settings, map[string]any{"hw_decode": true}) // the user may turn it off afterwards
	create := map[string]any{"sceneName": scene, "inputName": obsSourceName, "inputKind": obsSourceKind, "inputSettings": settings}
	if err := obs.call(ctx, "CreateInput", create, nil); err != nil {
		return err
	}
	log.Printf("OBS: source %q added to the scene %q", obsSourceName, scene)
	return nil
}

// sceneBeingEdited is the preview scene in Studio Mode, where a new source does
// not go on air at once, and the program scene otherwise.
func sceneBeingEdited(ctx context.Context, obs *obsClient) (string, error) {
	var studio struct {
		StudioModeEnabled bool `json:"studioModeEnabled"`
	}
	if err := obs.call(ctx, "GetStudioModeEnabled", nil, &studio); err != nil {
		return "", err
	}
	request := "GetCurrentProgramScene"
	if studio.StudioModeEnabled {
		request = "GetCurrentPreviewScene"
	}
	var current struct {
		SceneName               string `json:"sceneName"`
		CurrentProgramSceneName string `json:"currentProgramSceneName"` // obs-websocket before 5.5
		CurrentPreviewSceneName string `json:"currentPreviewSceneName"`
	}
	if err := obs.call(ctx, request, nil, &current); err != nil {
		return "", err
	}
	scene := cmp.Or(current.SceneName, current.CurrentProgramSceneName, current.CurrentPreviewSceneName)
	if scene == "" {
		return "", fmt.Errorf("OBS has no current scene to add %q to", obsSourceName)
	}
	return scene, nil
}

// obsStreamURL is the address OBS reads /stream.flv from: this PC's loopback
// when OBS runs here, its network address otherwise. "" when OBS cannot reach
// the web server: it is off, or on loopback only while OBS is on another PC.
// The web server listens on IPv4 only: "localhost" could lead OBS to ::1.
func obsStreamURL(option, localURL, lanURL string) string {
	switch {
	case localURL == "":
		return ""
	case obsIsLocal(option):
		return strings.Replace(localURL, "//localhost:", "//127.0.0.1:", 1) + "/stream.flv"
	case lanURL == "":
		return ""
	default:
		return lanURL + "/stream.flv"
	}
}

func obsIsLocal(option string) bool {
	if option == "auto" {
		return true
	}
	host, _, _ := net.SplitHostPort(option)
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}
