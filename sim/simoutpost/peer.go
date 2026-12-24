package simoutpost

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/spec"
)

// The simulators of one lab reach each other's components (#3984): a UCC
// platform at headquarters manages the components of every site, and each
// site's components are served by that site's own simulator. A simulator
// answers the others on the lab network only, for the three things a platform
// asks of a component: what volume it holds, set it, and reboot it.

// PeerAddrEnv is the address this simulator answers the lab's other
// simulators on, its outpost's name and a port ("edge-hq:9970"), and the port
// it asks them on. PeerTokenEnv is the token they share. The lab sets both
// where it runs more than one simulator; unset, a platform reaches only the
// components its own simulator serves.
const (
	PeerAddrEnv  = "OMNIGLASS_SIM_PEER_ADDR"
	PeerTokenEnv = "OMNIGLASS_SIM_PEER_TOKEN"
)

const (
	peerTimeout = 2 * time.Second
	// peerHeld is how long one answer to "what do you serve" is used, so a
	// platform listing every volume of a site asks its simulator once, and a
	// simulator that is down is not dialled for each of its components.
	peerHeld = time.Second
)

// peerComponent is a component as its simulator describes it to another.
type peerComponent struct {
	Volume *float64 `json:"volume,omitempty"`
}

type peerAnswer struct {
	Components map[string]peerComponent `json:"components,omitempty"`
	Volume     *float64                 `json:"volume,omitempty"`
	Error      string                   `json:"error,omitempty"`
}

// peerHandler answers the lab's other simulators for the components this
// engine serves.
func peerHandler(engine *sim.Engine, token string) http.Handler {
	mux := http.NewServeMux()
	answerWith := func(w http.ResponseWriter, status int, a peerAnswer) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(a)
	}
	// act runs one request on the component the path names.
	act := func(do func(spec.Managed, *http.Request) (peerAnswer, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			name := r.PathValue("name")
			m, ok := engine.Managed(name)
			if !ok {
				answerWith(w, http.StatusNotFound, peerAnswer{Error: name + " is not served here"})
				return
			}
			a, err := do(m, r)
			if err != nil {
				answerWith(w, http.StatusConflict, peerAnswer{Error: err.Error()})
				return
			}
			answerWith(w, http.StatusOK, a)
		}
	}
	mux.HandleFunc("GET /components", func(w http.ResponseWriter, _ *http.Request) {
		out := map[string]peerComponent{}
		for _, c := range engine.Components() {
			m, ok := engine.Managed(c.Hostname)
			if !ok {
				continue
			}
			var p peerComponent
			if v, has := m.Volume(); has {
				p.Volume = &v
			}
			out[c.Hostname] = p
		}
		answerWith(w, http.StatusOK, peerAnswer{Components: out})
	})
	mux.HandleFunc("POST /components/{name}/reboot", act(func(m spec.Managed, _ *http.Request) (peerAnswer, error) {
		return peerAnswer{}, m.Reboot()
	}))
	mux.HandleFunc("POST /components/{name}/volume", act(func(m spec.Managed, r *http.Request) (peerAnswer, error) {
		var req peerComponent
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Volume == nil {
			return peerAnswer{}, errors.New("a volume request names no volume")
		}
		if err := m.SetVolume(*req.Volume); err != nil {
			return peerAnswer{}, err
		}
		held, _ := m.Volume()
		return peerAnswer{Volume: &held}, nil
	}))
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			answerWith(w, http.StatusUnauthorized, peerAnswer{Error: "not a simulator of this lab"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// servePeers answers the lab's other simulators on addr until the returned
// stop is called.
func servePeers(addr, token string, engine *sim.Engine) (stop func(), err error) {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("sim: listen for the lab's other simulators: %w", err)
	}
	srv := &http.Server{Handler: peerHandler(engine, token), ReadHeaderTimeout: peerTimeout}
	go func() {
		if err := srv.Serve(lis); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("sim: stopped answering the lab's other simulators", "error", err)
		}
	}()
	return func() { _ = srv.Close() }, nil
}

// peerClient asks the simulator beside one outpost.
type peerClient struct {
	base, token string
	http        *http.Client

	mu    sync.Mutex
	asked time.Time
	held  map[string]peerComponent
}

// remoteManaged reaches a component through the simulator beside its outpost,
// at the URL base gives for that outpost.
func remoteManaged(base func(outpost string) string, token string) sim.RemoteManaged {
	// Never through a proxy: the other simulator is on the lab's own network.
	hc := &http.Client{Timeout: peerTimeout, Transport: &http.Transport{}}
	var mu sync.Mutex
	clients := map[string]*peerClient{}
	return func(outpost, component string) (spec.Managed, bool) {
		mu.Lock()
		c := clients[outpost]
		if c == nil {
			c = &peerClient{base: base(outpost), token: token, http: hc}
			clients[outpost] = c
		}
		mu.Unlock()
		p, ok := c.components()[component]
		if !ok {
			return nil, false
		}
		return &peerManaged{c: c, name: component, volume: p.Volume}, true
	}
}

// components is what the other simulator serves, asked at most once per
// peerHeld; none when it cannot be asked.
func (c *peerClient) components() map[string]peerComponent {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.asked.IsZero() && time.Since(c.asked) < peerHeld {
		return c.held
	}
	a, err := c.call(http.MethodGet, "/components", nil)
	if err != nil {
		slog.Warn("sim: cannot ask another simulator", "url", c.base, "error", err)
	}
	c.asked, c.held = time.Now(), a.Components
	return c.held
}

// stale makes the next read ask again, after a change.
func (c *peerClient) stale() {
	c.mu.Lock()
	c.asked = time.Time{}
	c.mu.Unlock()
}

func (c *peerClient) call(method, path string, body any) (peerAnswer, error) {
	var a peerAnswer
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return a, err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, in)
	if err != nil {
		return a, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return a, err
	}
	defer res.Body.Close()
	decodeErr := json.NewDecoder(res.Body).Decode(&a)
	if res.StatusCode != http.StatusOK {
		if a.Error == "" {
			a.Error = res.Status
		}
		return peerAnswer{}, errors.New(a.Error)
	}
	return a, decodeErr
}

// peerManaged is a component another simulator serves, as spec.Managed.
type peerManaged struct {
	c      *peerClient
	name   string
	volume *float64
}

func (m *peerManaged) Volume() (float64, bool) {
	if m.volume == nil {
		return 0, false
	}
	return *m.volume, true
}

func (m *peerManaged) SetVolume(ratio float64) error {
	a, err := m.c.call(http.MethodPost, "/components/"+url.PathEscape(m.name)+"/volume", peerComponent{Volume: &ratio})
	m.c.stale()
	if err != nil {
		return err
	}
	m.volume = a.Volume
	return nil
}

func (m *peerManaged) Reboot() error {
	_, err := m.c.call(http.MethodPost, "/components/"+url.PathEscape(m.name)+"/reboot", nil)
	m.c.stale()
	return err
}
