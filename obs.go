package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// The obs-websocket v5 protocol: https://github.com/obsproject/obs-websocket/blob/master/docs/generated/protocol.md
const (
	opHello      = 0
	opIdentify   = 1
	opIdentified = 2
	opReidentify = 3
	opEvent      = 5
	opRequest    = 6
	opResponse   = 7

	obsDefaultPort = 4455

	obsResourceNotFound = 600 // a request status code

	obsVolumeMeters = 1 << 16 // the InputVolumeMeters event subscription
)

var (
	// obsRetryEvery is how long ps5cast waits before trying to reach OBS again.
	obsRetryEvery = 5 * time.Second
	// obsHandshakeTimeout bounds the connection to something that is not OBS.
	obsHandshakeTimeout = 5 * time.Second

	errOBSPassword = errors.New("OBS refused the password")
	errOBSGone     = errors.New("OBS disconnected")
)

type obsMessage struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

type obsHello struct {
	ObsWebSocketVersion string `json:"obsWebSocketVersion"`
	Authentication      *struct {
		Challenge string `json:"challenge"`
		Salt      string `json:"salt"`
	} `json:"authentication"`
}

type obsIdentify struct {
	RPCVersion         int    `json:"rpcVersion"`
	Authentication     string `json:"authentication,omitempty"`
	EventSubscriptions int    `json:"eventSubscriptions"`
}

type obsRequest struct {
	RequestType string `json:"requestType"`
	RequestID   string `json:"requestId"`
	RequestData any    `json:"requestData,omitempty"`
}

type obsResponse struct {
	RequestType   string `json:"requestType"`
	RequestID     string `json:"requestId"`
	RequestStatus struct {
		Result  bool   `json:"result"`
		Code    int    `json:"code"`
		Comment string `json:"comment"`
	} `json:"requestStatus"`
	ResponseData json.RawMessage `json:"responseData"`
}

type obsEvent struct {
	EventType string          `json:"eventType"`
	EventData json.RawMessage `json:"eventData"`
}

// obsAuthentication answers OBS's challenge without sending the password.
func obsAuthentication(password, salt, challenge string) string {
	secret := sha256.Sum256([]byte(password + salt))
	answer := sha256.Sum256([]byte(base64.StdEncoding.EncodeToString(secret[:]) + challenge))
	return base64.StdEncoding.EncodeToString(answer[:])
}

// obsClient is a connection to OBS's WebSocket server. Its calls may run
// from several goroutines.
type obsClient struct {
	ws      *websocket.Conn
	version string // of obs-websocket

	mu      sync.Mutex
	nextID  int
	pending map[string]chan obsResponse

	// events gets the events subscribed to; when nobody reads them fast
	// enough, the newest are dropped.
	events chan obsEvent

	closed chan struct{}
	once   sync.Once
}

func dialOBS(ctx context.Context, addr, password string) (*obsClient, error) {
	config, err := websocket.NewConfig("ws://"+addr, "http://localhost/")
	if err != nil {
		return nil, err
	}
	ws, err := config.DialContext(ctx)
	if err != nil {
		return nil, err
	}
	version, err := identify(ws, password)
	if err != nil {
		ws.Close()
		return nil, err
	}
	client := &obsClient{ws: ws, version: version, pending: map[string]chan obsResponse{}, events: make(chan obsEvent, 64), closed: make(chan struct{})}
	go client.read()
	return client, nil
}

// identify goes through OBS's greeting and returns its obs-websocket version.
func identify(ws *websocket.Conn, password string) (string, error) {
	ws.SetDeadline(time.Now().Add(obsHandshakeTimeout))
	defer ws.SetDeadline(time.Time{})

	var hello obsHello
	if err := receiveOBS(ws, opHello, &hello); err != nil {
		return "", fmt.Errorf("no greeting from OBS: %w", err)
	}
	request := obsIdentify{RPCVersion: 1}
	if auth := hello.Authentication; auth != nil {
		request.Authentication = obsAuthentication(password, auth.Salt, auth.Challenge)
	}
	if err := sendOBS(ws, opIdentify, request); err != nil {
		return "", err
	}
	var identified struct{}
	if err := receiveOBS(ws, opIdentified, &identified); err != nil {
		if hello.Authentication != nil && errors.Is(err, io.EOF) {
			return "", errOBSPassword // OBS closes the connection on a wrong password
		}
		return "", err
	}
	return hello.ObsWebSocketVersion, nil
}

// sendOBS gives up after obsHandshakeTimeout: an OBS that stopped reading
// would otherwise hold the write, and Close with it, for good.
func sendOBS(ws *websocket.Conn, op int, d any) error {
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	ws.SetWriteDeadline(time.Now().Add(obsHandshakeTimeout))
	return websocket.JSON.Send(ws, obsMessage{Op: op, D: data})
}

func receiveOBS(ws *websocket.Conn, op int, d any) error {
	var message obsMessage
	if err := websocket.JSON.Receive(ws, &message); err != nil {
		return err
	}
	if message.Op != op {
		return fmt.Errorf("OBS sent op %d, want %d", message.Op, op)
	}
	return json.Unmarshal(message.D, d)
}

// read hands each answer to the call waiting for it, until OBS goes away.
func (c *obsClient) read() {
	defer c.Close()
	for {
		var message obsMessage
		if err := websocket.JSON.Receive(c.ws, &message); err != nil {
			return
		}
		if message.Op == opEvent {
			var event obsEvent
			if json.Unmarshal(message.D, &event) == nil {
				select {
				case c.events <- event:
				default:
				}
			}
			continue
		}
		if message.Op != opResponse {
			continue
		}
		var response obsResponse
		if json.Unmarshal(message.D, &response) != nil {
			continue
		}
		c.mu.Lock()
		answer := c.pending[response.RequestID]
		c.mu.Unlock()
		select {
		case answer <- response:
		default: // nobody waits for it, or an answer came twice
		}
	}
}

// obsRequestError is a request OBS answered with a failure.
type obsRequestError struct {
	request string
	code    int
	comment string
}

func (e *obsRequestError) Error() string {
	return fmt.Sprintf("OBS %s: %s (code %d)", e.request, e.comment, e.code)
}

// call sends one request to OBS and decodes its answer into out (nil skips it).
func (c *obsClient) call(ctx context.Context, requestType string, data, out any) error {
	answer := make(chan obsResponse, 1)
	c.mu.Lock()
	c.nextID++
	id := strconv.Itoa(c.nextID)
	c.pending[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := sendOBS(c.ws, opRequest, obsRequest{RequestType: requestType, RequestID: id, RequestData: data}); err != nil {
		return fmt.Errorf("OBS %s: %w", requestType, err)
	}
	select {
	case response := <-answer:
		status := response.RequestStatus
		if !status.Result {
			return &obsRequestError{request: requestType, code: status.Code, comment: status.Comment}
		}
		if out == nil || len(response.ResponseData) == 0 {
			return nil
		}
		return json.Unmarshal(response.ResponseData, out)
	case <-c.closed:
		return fmt.Errorf("OBS %s: %w", requestType, errOBSGone)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// subscribe replaces the events OBS sends: a mask of event subscriptions.
func (c *obsClient) subscribe(mask int) error {
	return sendOBS(c.ws, opReidentify, map[string]int{"eventSubscriptions": mask})
}

func (c *obsClient) done() <-chan struct{} { return c.closed }

func (c *obsClient) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.ws.Close()
	})
	return nil
}

// obsTarget is where ps5cast finds OBS.
type obsTarget struct {
	addr     string
	password string
	enabled  bool // false when OBS's settings say its WebSocket server is off
}

// obsSettings is what obs-websocket saves in its config.json.
type obsSettings struct {
	ServerEnabled  bool   `json:"server_enabled"`
	ServerPort     int    `json:"server_port"`
	AuthRequired   bool   `json:"auth_required"`
	ServerPassword string `json:"server_password"`
}

// findOBS turns the -obs option into a target. With "auto", OBS runs on this
// PC: its address and password come from OBS's own settings, in configDir.
// envPassword, when set, is the password in every case.
func findOBS(option, configDir, envPassword string) obsTarget {
	target := obsTarget{addr: option, password: envPassword, enabled: true}
	if option != "auto" {
		return target
	}
	port := obsDefaultPort
	target.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	data, err := os.ReadFile(filepath.Join(configDir, "obs-studio", "plugin_config", "obs-websocket", "config.json"))
	var settings obsSettings
	if err != nil || json.Unmarshal(data, &settings) != nil {
		return target
	}
	if settings.ServerPort > 0 {
		target.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(settings.ServerPort))
	}
	target.enabled = settings.ServerEnabled
	if envPassword == "" && settings.AuthRequired {
		target.password = settings.ServerPassword
	}
	return target
}

// watchOBS keeps ps5cast connected to OBS until ctx ends: it tries every
// obsRetryEvery, quietly, and hands each new connection to ready, whose
// context ends with the connection. The connection closes once ready returns.
func watchOBS(ctx context.Context, target func() obsTarget, ready func(context.Context, *obsClient)) {
	var lastProblem string // told once, until it changes or a connection succeeds
	for {
		where := target()
		dialCtx, cancel := context.WithTimeout(ctx, obsHandshakeTimeout)
		client, err := dialOBS(dialCtx, where.addr, where.password)
		cancel()
		if ctx.Err() != nil {
			if client != nil {
				client.Close()
			}
			return
		}
		if err != nil {
			if problem := obsProblem(where, err); problem != lastProblem {
				log.Print(problem)
				lastProblem = problem
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(obsRetryEvery):
			}
			continue
		}

		lastProblem = ""
		log.Printf("OBS connected at %s (obs-websocket %s)", where.addr, client.version)
		connCtx, stop := context.WithCancel(ctx)
		readyDone := make(chan struct{})
		go func() {
			defer close(readyDone)
			ready(connCtx, client)
		}()
		select {
		case <-client.done():
			log.Print("OBS disconnected: ps5cast will reconnect when it is back")
		case <-ctx.Done():
		}
		stop()
		<-readyDone // ready may still talk to OBS to undo what it did
		client.Close()
		select { // OBS shutting down may let ps5cast in and drop it at once
		case <-ctx.Done():
			return
		case <-time.After(obsRetryEvery):
		}
	}
}

func obsProblem(where obsTarget, err error) string {
	switch {
	case errors.Is(err, errOBSPassword):
		return fmt.Sprintf("OBS at %s refused the password: set PS5CAST_OBS_PASSWORD to the one in OBS → Tools → WebSocket Server Settings", where.addr)
	case !where.enabled:
		return fmt.Sprintf("OBS not reachable at %s: turn on its WebSocket server in OBS → Tools → WebSocket Server Settings", where.addr)
	default:
		return fmt.Sprintf("OBS not reachable at %s (%v): ps5cast keeps trying quietly", where.addr, err)
	}
}

// checkOBSOption accepts auto, off, or a host:port.
func checkOBSOption(option string) error {
	if option == "auto" || option == "off" {
		return nil
	}
	if host, port, err := net.SplitHostPort(option); err != nil || host == "" || port == "" {
		return fmt.Errorf("-obs must be auto, off or host:port (such as 192.168.1.30:4455), got %q", option)
	}
	return nil
}
