package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// The example of the obs-websocket protocol documentation; the expected string
// was computed apart, from the steps the documentation describes.
func TestOBSAuthenticationMatchesTheProtocolExample(t *testing.T) {
	got := obsAuthentication("supersecretpassword", "lM1GncleQOaCu9lT1yeUZhFYnqhsLLP1G5lAGo3ixaI=", "+IxH4CnCiqpX1rM9scsNynZzbOe4KhDeYcTNS3PDaeY=")
	if want := "1Ct943GAT+6YQUUX47Ia/ncufilbe6+oD6lY+5kaCu4="; got != want {
		t.Errorf("authentication = %q, want %q", got, want)
	}
}

// fakeOBS is an obs-websocket server: it checks the password like OBS does,
// answers the requests it knows and fails the others.
type fakeOBS struct {
	password string
	answers  map[string]any // requestType → responseData
	// handle, when set, answers instead of answers: responseData and status code.
	handle   func(obsRequest) (any, int)
	requests chan obsRequest
	events   int // eventSubscriptions of the Identify

	// meters are the InputVolumeMeters inputs sent, one event each, once a
	// Reidentify subscribes to them; reidentified gets every Reidentify's mask.
	meters       [][]obsMeter
	reidentified chan int
}

const fakeSalt, fakeChallenge = "salt", "challenge"

func startFakeOBS(t *testing.T, obs *fakeOBS) string {
	t.Helper()
	obs.requests = make(chan obsRequest, 100)
	srv := httptest.NewServer(websocket.Handler(obs.serve))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func (obs *fakeOBS) serve(ws *websocket.Conn) {
	hello := map[string]any{"obsWebSocketVersion": "5.5.2", "rpcVersion": 1}
	if obs.password != "" {
		hello["authentication"] = map[string]string{"salt": fakeSalt, "challenge": fakeChallenge}
	}
	send(ws, opHello, hello)

	var identify obsIdentify
	if !receive(ws, opIdentify, &identify) {
		return
	}
	if obs.password != "" && identify.Authentication != obsAuthentication(obs.password, fakeSalt, fakeChallenge) {
		return // OBS closes with code 4009
	}
	obs.events = identify.EventSubscriptions
	send(ws, opIdentified, map[string]int{"negotiatedRpcVersion": 1})

	for {
		var message obsMessage
		if websocket.JSON.Receive(ws, &message) != nil {
			return
		}
		if message.Op == opReidentify {
			var reidentify struct{ EventSubscriptions int }
			json.Unmarshal(message.D, &reidentify)
			if obs.reidentified != nil {
				obs.reidentified <- reidentify.EventSubscriptions
			}
			if reidentify.EventSubscriptions&obsVolumeMeters != 0 {
				go obs.sendMeters(ws)
			}
			continue
		}
		var request obsRequest
		if message.Op != opRequest || json.Unmarshal(message.D, &request) != nil {
			return
		}
		obs.requests <- request
		answer, code := obs.respond(request)
		status := map[string]any{"result": code == 100, "code": code}
		if code != 100 {
			status["comment"] = map[int]string{204: "unknown request", 400: "invalid", 600: "not found"}[code]
		}
		send(ws, opResponse, map[string]any{
			"requestType": request.RequestType, "requestId": request.RequestID,
			"requestStatus": status, "responseData": answer,
		})
	}
}

func (obs *fakeOBS) sendMeters(ws *websocket.Conn) {
	for _, inputs := range obs.meters {
		send(ws, opEvent, map[string]any{"eventType": "InputVolumeMeters", "eventIntent": obsVolumeMeters, "eventData": map[string]any{"inputs": inputs}})
		time.Sleep(5 * time.Millisecond)
	}
}

func (obs *fakeOBS) respond(request obsRequest) (any, int) {
	if obs.handle != nil {
		return obs.handle(request)
	}
	if answer, known := obs.answers[request.RequestType]; known {
		return answer, 100
	}
	return nil, 204
}

func send(ws *websocket.Conn, op int, d any) {
	data, _ := json.Marshal(d)
	websocket.JSON.Send(ws, obsMessage{Op: op, D: data})
}

func receive(ws *websocket.Conn, op int, d any) bool {
	var message obsMessage
	if websocket.JSON.Receive(ws, &message) != nil || message.Op != op {
		return false
	}
	return json.Unmarshal(message.D, d) == nil
}

func TestOBSClientCallsARequest(t *testing.T) {
	for _, password := range []string{"", "hunter2"} {
		obs := &fakeOBS{password: password, answers: map[string]any{"GetVersion": map[string]string{"obsVersion": "31.0.0"}}}
		addr := startFakeOBS(t, obs)

		client, err := dialOBS(context.Background(), addr, password)
		if err != nil {
			t.Fatalf("password %q: %v", password, err)
		}
		var version struct{ ObsVersion string }
		if err := client.call(context.Background(), "GetVersion", nil, &version); err != nil {
			t.Fatal(err)
		}
		client.Close()
		if version.ObsVersion != "31.0.0" {
			t.Errorf("obsVersion = %q, want 31.0.0", version.ObsVersion)
		}
		if obs.events != 0 {
			t.Errorf("subscribed to events %b, want none", obs.events)
		}
	}
}

func TestOBSClientReportsAWrongPassword(t *testing.T) {
	addr := startFakeOBS(t, &fakeOBS{password: "hunter2"})

	for _, password := range []string{"", "wrong"} {
		_, err := dialOBS(context.Background(), addr, password)
		if err == nil || !strings.Contains(err.Error(), "password") {
			t.Errorf("password %q: error = %v, want one about the password", password, err)
		}
	}
}

func TestOBSClientReportsAFailedRequest(t *testing.T) {
	client, err := dialOBS(context.Background(), startFakeOBS(t, &fakeOBS{}), "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	err = client.call(context.Background(), "Nope", map[string]string{"a": "b"}, nil)
	if err == nil || !strings.Contains(err.Error(), "Nope") || !strings.Contains(err.Error(), "unknown request") {
		t.Errorf("error = %v, want the request and OBS's comment", err)
	}
}

// When OBS quits, a call in progress ends instead of waiting forever.
func TestOBSCallEndsWhenOBSQuits(t *testing.T) {
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		send(ws, opHello, map[string]any{"rpcVersion": 1})
		var identify obsIdentify
		receive(ws, opIdentify, &identify)
		send(ws, opIdentified, map[string]int{"negotiatedRpcVersion": 1})
		var request obsRequest
		receive(ws, opRequest, &request) // and quit without answering
	}))
	t.Cleanup(srv.Close)

	client, err := dialOBS(context.Background(), strings.TrimPrefix(srv.URL, "http://"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	result := make(chan error, 1)
	go func() { result <- client.call(context.Background(), "GetVersion", nil, nil) }()

	select {
	case err := <-result:
		if err == nil {
			t.Error("a call OBS never answered succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call is still waiting after OBS quit")
	}
	select {
	case <-client.done():
	case <-time.After(time.Second):
		t.Error("the client does not say it is disconnected")
	}
}

func writeOBSConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "obs-studio", "plugin_config", "obs-websocket")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "config.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOBSTargetComesFromTheOption(t *testing.T) {
	config := writeOBSConfig(t, `{"server_enabled":true,"server_port":4460,"auth_required":true,"server_password":"fromobs"}`)

	for _, tc := range []struct {
		name, option, env string
		want              obsTarget
	}{
		{"auto reads OBS's own settings", "auto", "", obsTarget{addr: "127.0.0.1:4460", password: "fromobs", enabled: true}},
		{"the environment password wins", "auto", "fromenv", obsTarget{addr: "127.0.0.1:4460", password: "fromenv", enabled: true}},
		{"another PC: its address, the environment password", "192.168.1.30:4455", "fromenv", obsTarget{addr: "192.168.1.30:4455", password: "fromenv", enabled: true}},
		{"another PC: the local password is not sent", "192.168.1.30:4455", "", obsTarget{addr: "192.168.1.30:4455", enabled: true}},
	} {
		if got := findOBS(tc.option, config, tc.env); got != tc.want {
			t.Errorf("%s: target = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestOBSTargetWithoutOrWithAnOffServer(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         obsTarget
	}{
		{"no OBS settings: the default port", "", obsTarget{addr: "127.0.0.1:4455", enabled: true}},
		{"server off in OBS", `{"server_enabled":false,"server_port":4455,"auth_required":true,"server_password":"x"}`, obsTarget{addr: "127.0.0.1:4455", password: "x"}},
		{"no password required", `{"server_enabled":true,"server_port":4455,"auth_required":false,"server_password":"x"}`, obsTarget{addr: "127.0.0.1:4455", enabled: true}},
	} {
		dir := t.TempDir()
		if tc.config != "" {
			dir = writeOBSConfig(t, tc.config)
		}
		if got := findOBS("auto", dir, ""); got != tc.want {
			t.Errorf("%s: target = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// OBS started after ps5cast: the connection comes once OBS is there, and the
// console says it once, not at every try.
func TestWatchOBSConnectsOnceOBSIsThere(t *testing.T) {
	previous := obsRetryEvery
	obsRetryEvery = 20 * time.Millisecond
	t.Cleanup(func() { obsRetryEvery = previous })
	logged := consoleDuring(t)

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close() // nothing listens there until OBS "starts"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connected := make(chan *obsClient, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		watchOBS(ctx, func() obsTarget { return obsTarget{addr: addr, enabled: true} }, func(_ context.Context, c *obsClient) { connected <- c })
	}()

	time.Sleep(100 * time.Millisecond) // a few tries while OBS is not there
	obs := &fakeOBS{}
	obs.requests = make(chan obsRequest, 10)
	srv := httptest.NewUnstartedServer(websocket.Handler(obs.serve))
	if srv.Listener, err = net.Listen("tcp", addr); err != nil {
		t.Fatal(err)
	}
	srv.Start()
	t.Cleanup(srv.Close)
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("ps5cast did not connect once OBS was there")
	}
	cancel()
	<-finished

	for message, want := range map[string]int{"OBS not reachable": 1, "OBS connected": 1} {
		if got := strings.Count(logged.String(), message); got != want {
			t.Errorf("%q logged %d times, want %d:\n%s", message, got, want, logged.String())
		}
	}
}

// Something that accepts ps5cast and drops it at once (OBS shutting down) must
// not make it reconnect in a loop.
func TestWatchOBSWaitsAfterADisconnection(t *testing.T) {
	previous := obsRetryEvery
	obsRetryEvery = 50 * time.Millisecond
	t.Cleanup(func() { obsRetryEvery = previous })
	logged := consoleDuring(t)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		send(ws, opHello, map[string]any{"rpcVersion": 1})
		var identify obsIdentify
		receive(ws, opIdentify, &identify)
		send(ws, opIdentified, map[string]int{"negotiatedRpcVersion": 1})
	}))
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	watchOBS(ctx, func() obsTarget { return obsTarget{addr: addr, enabled: true} }, func(context.Context, *obsClient) {})
	if got := strings.Count(logged.String(), "OBS connected"); got > 7 {
		t.Errorf("connected %d times in 300 ms with a 50 ms retry: it does not wait", got)
	}
}

// A slow OBS that requires a password is not reported as refusing it.
func TestSlowOBSIsNotAWrongPassword(t *testing.T) {
	previous := obsHandshakeTimeout
	obsHandshakeTimeout = 100 * time.Millisecond
	t.Cleanup(func() { obsHandshakeTimeout = previous })
	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		send(ws, opHello, map[string]any{"rpcVersion": 1, "authentication": map[string]string{"salt": "s", "challenge": "c"}})
		time.Sleep(time.Second) // never identifies in time
	}))
	t.Cleanup(srv.Close)

	_, err := dialOBS(context.Background(), strings.TrimPrefix(srv.URL, "http://"), "right")
	if err == nil || errors.Is(err, errOBSPassword) {
		t.Errorf("error = %v, want a timeout, not a wrong password", err)
	}
}

func TestOBSOptionIsChecked(t *testing.T) {
	for option, valid := range map[string]bool{
		"auto": true, "off": true, "192.168.1.30:4455": true, "localhost:4455": true,
		"": false, "OFF": false, "192.168.1.30": false, "192.168.1.30:": false,
	} {
		if err := checkOBSOption(option); (err == nil) != valid {
			t.Errorf("-obs %q: error = %v, want valid=%t", option, err, valid)
		}
	}
}

// On quitting, ps5cast still talks to OBS to put its delays back: the
// connection closes only once that is done.
func TestWatchOBSLetsReadyFinishBeforeClosing(t *testing.T) {
	consoleDuring(t)
	addr := startFakeOBS(t, &fakeOBS{answers: map[string]any{"GetVersion": map[string]string{"obsVersion": "31"}}})
	ctx, cancel := context.WithCancel(context.Background())
	connected := make(chan struct{})
	afterQuit := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		watchOBS(ctx, func() obsTarget { return obsTarget{addr: addr, enabled: true} }, func(ctx context.Context, c *obsClient) {
			close(connected)
			<-ctx.Done()
			afterQuit <- c.call(context.Background(), "GetVersion", nil, nil)
		})
	}()

	<-connected
	cancel()
	<-finished
	if err := <-afterQuit; err != nil {
		t.Errorf("a call after quitting failed: %v", err)
	}
}
