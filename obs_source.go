package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
)

const obsSourceName = "PS5 (ps5cast)"

// ps5SourceSettings are the Media Source settings that keep the latency of
// /stream.flv constant in OBS: no extra buffering, a quick reconnection after
// the PS5 restarts its broadcast, and no restart when the scene changes.
func ps5SourceSettings(streamURL string) map[string]any {
	return map[string]any{
		"is_local_file":       false,
		"input":               streamURL,
		"reconnect_delay_sec": 1,
		"buffering_mb":        0,
		"hw_decode":           true,
		"restart_on_activate": false,
		"close_when_inactive": false,
	}
}

// setUpPS5Source points the PS5 source at streamURL, creating it in the
// current scene when OBS has none. The user's other settings on it, and where
// they put it, are left alone.
func setUpPS5Source(ctx context.Context, obs *obsClient, streamURL string) error {
	settings := ps5SourceSettings(streamURL)
	err := obs.call(ctx, "SetInputSettings", map[string]any{"inputName": obsSourceName, "inputSettings": settings, "overlay": true}, nil)
	var failed *obsRequestError
	if !errors.As(err, &failed) || failed.code != obsResourceNotFound {
		return err
	}

	var current struct {
		SceneName               string `json:"sceneName"`
		CurrentProgramSceneName string `json:"currentProgramSceneName"` // obs-websocket before 5.5
	}
	if err := obs.call(ctx, "GetCurrentProgramScene", nil, &current); err != nil {
		return err
	}
	scene := cmp.Or(current.SceneName, current.CurrentProgramSceneName)
	if scene == "" {
		return fmt.Errorf("OBS has no current scene to add %q to", obsSourceName)
	}
	create := map[string]any{"sceneName": scene, "inputName": obsSourceName, "inputKind": "ffmpeg_source", "inputSettings": settings}
	if err := obs.call(ctx, "CreateInput", create, nil); err != nil {
		return err
	}
	log.Printf("OBS: source %q added to the scene %q", obsSourceName, scene)
	return nil
}

// obsStreamURL is the address OBS reads /stream.flv from: this PC's loopback
// when OBS runs here, its network address otherwise. "" without a web server.
// The web server listens on IPv4 only: "localhost" could lead OBS to ::1.
func obsStreamURL(option, localURL, lanURL string) string {
	switch {
	case localURL == "":
		return ""
	case option == "auto" || lanURL == "":
		return strings.Replace(localURL, "//localhost:", "//127.0.0.1:", 1) + "/stream.flv"
	default:
		return lanURL + "/stream.flv"
	}
}
