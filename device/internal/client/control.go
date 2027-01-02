package client

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/wilbowes/EchoMuse/internal/bindings/als"
	"github.com/wilbowes/EchoMuse/internal/clock"
	"github.com/wilbowes/EchoMuse/internal/config"
	"github.com/wilbowes/EchoMuse/internal/discovery"
	"github.com/wilbowes/EchoMuse/internal/listen"
	"github.com/wilbowes/EchoMuse/internal/platform"
	"github.com/wilbowes/EchoMuse/internal/relay"
	"github.com/wilbowes/EchoMuse/pkg/board"
	"github.com/wilbowes/EchoMuse/pkg/buttons"
	"github.com/wilbowes/EchoMuse/pkg/led"
)

// Version is set at build time via ldflags:
//
//	-ldflags "-X github.com/wilbowes/EchoMuse/internal/client.Version=v2.1.0"
var Version = "dev"

// monoEpoch anchors MonoMs. A time.Time from time.Now carries a monotonic
// reading, so a difference between two of them ignores the wall clock being
// stepped — which the controller does on every ack (time_ms).
var monoEpoch = time.Now()

// micUnavailable is why this device has no microphone, "" when it has one.
// Set once at startup, before any connection.
var micUnavailable atomic.Value

// SetMicUnavailable records that the device runs without a microphone.
func SetMicUnavailable(reason string) { micUnavailable.Store(reason) }

// MicUnavailable is why the device has no microphone, "" when it has one.
func MicUnavailable() string {
	s, _ := micUnavailable.Load().(string)
	return s
}

// MonoMs is t on this process's monotonic clock, in ms. It rides ping replies
// and wakes so the controller can map it onto its own clock through the
// cleanest exchange it has seen (em_listen.DeviceClock) and date a wake by
// when it was captured, however long the message spent in flight.
func MonoMs(t time.Time) int64 { return t.Sub(monoEpoch).Milliseconds() }

// ─── Message types ────────────────────────────────────────────────────────────

type controlMessage struct {
	Type             string          `json:"type"`
	DeviceID         string          `json:"device_id,omitempty"`
	ClickType        int             `json:"clickType,omitempty"`
	Down             bool            `json:"down,omitempty"`
	LEDs             json.RawMessage `json:"leds,omitempty"`
	LockMic          bool            `json:"lock_mic,omitempty"`
	NoSpeechTimeoutS json.RawMessage `json:"no_speech_timeout_s,omitempty"`
	// Features is the controller's own capability list, sent on the ack.
	// It is the mirror of the device's `capabilities` in the register
	// message, and exists for the same reason: negotiate by capability,
	// never by version string. Absent on older controllers, which is
	// exactly how absence should read — as "does not do this".
	Features []string `json:"features,omitempty"`
	// TimeMs is the controller's wall clock in unix milliseconds, sent on the
	// ack. An Echo has no RTC that survives a power cut and boots reading
	// 2010; under emOS nothing ever corrects that, because bionic resolves
	// through Android's property service and so no bionic-linked binary there
	// has DNS for an NTP pool. Absent from older controllers, which correctly
	// reads as "no opinion" — see clock.ShouldStep.
	TimeMs int64 `json:"time_ms,omitempty"`
	// Session is the private-listening session a listen_ack or listen_close
	// refers to (docs/listening.md).
	Session uint32 `json:"session,omitempty"`
}

// ─── Callbacks ────────────────────────────────────────────────────────────────

// LEDCallback receives a ring frame plus the controller's optional
// listening hint: non-nil when the message carried "listening", telling
// the server explicitly whether this frame is the listening ring (which
// enables the direction overlay). Nil on frames from older controllers —
// the server falls back to its all-green heuristic.
type LEDCallback func(leds []led.Led, listening *bool)

// LEDAnimCallback receives the raw led_anim spec JSON (the "anim" object);
// the server package unmarshals it into its own AnimSpec type.
type LEDAnimCallback func(spec json.RawMessage)
type MicStartCallback func(lockMic bool, timeout time.Duration)

// Decode separately so a malformed optional field cannot discard mic_start.
func (m controlMessage) micTimeout() time.Duration {
	if !m.LockMic {
		return 0
	}
	var seconds int
	if json.Unmarshal(m.NoSpeechTimeoutS, &seconds) != nil || seconds < 1 || seconds > 15 {
		return noSpeechTimeout
	}
	return time.Duration(seconds) * time.Second
}

type MicStopCallback func()
type StateCallback func()
type ConfigAppliedCallback func(msg config.ConfigMessage)
type VolumeSetCallback func(level int)
type BeamLockCallback func(lock bool)

// ListenCallback receives listen_ack / listen_close, by type.
type ListenCallback func(kind string, session uint32)

// WifiChangeCallback receives a wifi_change request, with the SSID as its exact
// bytes (see internal/wifi/ssid.go). It must return
// quickly (the executor runs in its own goroutine) — the control
// connection is about to drop when the network switches.
type WifiChangeCallback func(ssid []byte, psk string)

// ─── ControlClient ────────────────────────────────────────────────────────────

type ControlClient struct {
	deviceID string

	ledCallback           LEDCallback
	ledAnimCallback       LEDAnimCallback
	micStartCallback      MicStartCallback
	micStopCallback       MicStopCallback
	disconnectedCallback  StateCallback
	connectedCallback     StateCallback
	pendingCallback       StateCallback
	refusedCallback       StateCallback
	configAppliedCallback ConfigAppliedCallback
	playCueCallback       func(string)
	identifyCallback      StateCallback
	sendspinTokenCallback func() map[string]any
	volumeSetCallback     VolumeSetCallback
	beamLockCallback      BeamLockCallback
	speakerFlushCallback  StateCallback
	musicFlushCallback    StateCallback
	duckCallback          func(on bool)
	wifiChangeCallback    WifiChangeCallback
	wifiCommitCallback    StateCallback
	wifiScanCallback      StateCallback
	listenCallback        ListenCallback

	conn    *websocket.Conn
	connTLS bool         // conn is over wss; guarded by connMu
	lastRx  atomic.Int64 // UnixNano of the last thing heard on /control
	connMu  sync.Mutex

	// features is what the CONTROLLER announced on the ack. Guarded by its
	// own mutex rather than connMu: HasFeature is read on the scanner's
	// flush path, and making it wait on the connection write mutex would
	// couple the two things this change exists to separate.
	featureMu sync.Mutex
	features  map[string]bool

	// serverBaseURL is the WebSocket base URL actually in use
	// ("ws://host:port" or "wss://host:tlsport"), set on successful
	// connect. Used by the shell dialler to connect back to the
	// controller on the same plane. lastServer keeps the discovered
	// controller info (incl. TLS port) for the mDNS-skipping fast path.
	serverBaseURL string
	// registeredWith is the server of the last connect that registered.
	registeredWith *discovery.ServerInfo
	lastServer     *discovery.ServerInfo
	// Run's goroutine only. savedFailed: the saved home answered but did not
	// take us, so the next round leaves it out. wasAway: the last connection
	// was through the relay.
	savedFailed  bool
	wasAway      bool
	serverAddrMu sync.RWMutex

	// shellCancel cancels a running shell session when shell_close is received.
	shellCancel context.CancelFunc
	shellMu     sync.Mutex
	// shellsLive counts running shell sessions — the dashboard console and
	// the controller's programmatic ones (OTA, asset pushes) alike.
	shellsLive atomic.Int32
	wentHome   atomic.Int64 // UnixNano of the last time we left the relay for home

	// pair is the pairing window opened by a held action button (pairing.go).
	pair *pairState
}

// ShellActive reports whether any shell session is running. Typing in the
// console is a round trip per keystroke and a transfer is bulk, and both
// stutter while the BLE scan runs, so the scanner yields for them.
func (c *ControlClient) ShellActive() bool { return c.shellsLive.Load() > 0 }

func NewControlClient(
	deviceID string,
	ledCallback LEDCallback,
	micStartCallback MicStartCallback,
	micStopCallback MicStopCallback,
) *ControlClient {
	return &ControlClient{
		deviceID:         deviceID,
		ledCallback:      ledCallback,
		micStartCallback: micStartCallback,
		micStopCallback:  micStopCallback,
		pair:             newPairState(),
	}
}

func (c *ControlClient) OnLEDAnim(cb LEDAnimCallback)             { c.ledAnimCallback = cb }
func (c *ControlClient) OnListen(cb ListenCallback)               { c.listenCallback = cb }
func (c *ControlClient) OnDisconnected(cb StateCallback)          { c.disconnectedCallback = cb }
func (c *ControlClient) OnConnected(cb StateCallback)             { c.connectedCallback = cb }
func (c *ControlClient) OnPending(cb StateCallback)               { c.pendingCallback = cb }
func (c *ControlClient) OnRefused(cb StateCallback)               { c.refusedCallback = cb }
func (c *ControlClient) OnConfigApplied(cb ConfigAppliedCallback) { c.configAppliedCallback = cb }
func (c *ControlClient) OnPlayCue(cb func(string))                { c.playCueCallback = cb }
func (c *ControlClient) OnIdentify(cb StateCallback)              { c.identifyCallback = cb }
func (c *ControlClient) OnVolumeSet(cb VolumeSetCallback)         { c.volumeSetCallback = cb }
func (c *ControlClient) OnBeamLock(cb BeamLockCallback)           { c.beamLockCallback = cb }
func (c *ControlClient) OnSpeakerFlush(cb StateCallback)          { c.speakerFlushCallback = cb }
func (c *ControlClient) OnMusicFlush(cb StateCallback)            { c.musicFlushCallback = cb }
func (c *ControlClient) OnDuck(cb func(on bool))                  { c.duckCallback = cb }
func (c *ControlClient) OnWifiChange(cb WifiChangeCallback)       { c.wifiChangeCallback = cb }
func (c *ControlClient) OnWifiCommit(cb StateCallback)            { c.wifiCommitCallback = cb }
func (c *ControlClient) OnWifiScan(cb StateCallback)              { c.wifiScanCallback = cb }

// OnSendspinToken answers the controller's request for the Sendspin pairing
// token, which the dashboard shows for pasting into Music Assistant. Asked
// for on demand rather than reported, because it is a secret: it never rides
// the stats report, which lands in support bundles. The callback returns nil
// when the player is off.
func (c *ControlClient) OnSendspinToken(cb func() map[string]any) { c.sendspinTokenCallback = cb }

// SendSendspinStatus reports the Sendspin player's state as it changes. The
// stats tick carries it too; this is what makes the dashboard follow a
// pairing or a stream starting without a 30s wait. Unknown message types are
// ignored by older controllers.
func (c *ControlClient) SendSendspinStatus(status any) error {
	return c.writeJSON(map[string]any{"type": "sendspin_status", "status": status})
}

// IsConnected reports whether the control WebSocket is registered and
// live — the wifi change executor's "controller reachable" gate.
func (c *ControlClient) IsConnected() bool {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	return c.conn != nil
}

// NewLink answers whether the controller has been reached since the first time
// it is asked, which drops the link there was. A connection outlives the
// network under it by up to wsPongWait, so after a WiFi change IsConnected says
// yes on a network the controller is not on: 035T, moved to a phone's hotspot,
// called that a success after 2 s and never went back (2026-12-30).
func (c *ControlClient) NewLink() func() bool {
	var old *websocket.Conn
	asked := false
	return func() bool {
		c.connMu.Lock()
		cur := c.conn
		c.connMu.Unlock()
		if !asked {
			asked, old = true, cur
			if old != nil {
				old.Close() // Run redials
			}
			return false
		}
		return cur != nil && cur != old
	}
}

var errPending = fmt.Errorf("pending approval")

// errRefused: a controller answered and would not accept this device's
// credentials — its certificate is not signed by our CA, or it sent
// `refused`. Distinct from "no controller" because the owner can fix it, by
// holding the action button to pair (pairing.go), and the ring says so.
var errRefused = fmt.Errorf("controller refused this device's credentials")

// refusedByTLS reports whether a dial failed on certificate verification,
// i.e. something answered on the TLS port with a certificate our CA did not
// sign. Every other dial failure is "no controller".
func refusedByTLS(err error) bool {
	var v *tls.CertificateVerificationError
	return errors.As(err, &v)
}

// maxStaticAttempts is how many consecutive dial failures one configured
// endpoint gets before Run moves to the next target in the pass. 1 would
// tour the whole list on a single transient blip — a brief drop on the
// endpoint actually in front of the device costing a lap through every
// backup before trying it again, which is slower than just retrying it.
//
// maxMDNSAttempts is the same idea for the bounded mDNS slot at the end of a
// pass, and is deliberately 1, not maxStaticAttempts: the "don't abandon the
// endpoint in front of you too eagerly" argument is about a specific
// configured address, which mDNS has none of — a second browse immediately
// after the first found nothing is not "retrying the endpoint you're at",
// it's just a slower pass.
const (
	maxStaticAttempts = 2
	maxMDNSAttempts   = 1
)

// staticBackoff is the per-attempt wait after a failed static pass, indexed
// by how many full passes (every configured endpoint, then one bounded mDNS
// try) have failed in a row. Modelled on how VoIP phones hunt for DHCP
// options and a config server (settled design, #106): two fast passes so a
// genuinely brief blip resolves quickly, then a widening backoff so a
// controller that is really gone isn't hammered. Holds at the last value.
//
// Applied per attempt, not per pass, so the wall-clock time to tour the
// whole list scales with how many endpoints are configured — a pass at the
// 20s tier costs roughly (len(endpoints)+1)*20s, not a flat 20s. Chosen
// deliberately over a per-pass wait: it keeps individual dials evenly
// spaced regardless of backoff tier, and a static list is expected to stay
// short (the design's own examples show two or three entries), where the
// difference is seconds, not minutes. Reconsider this if a real deployment
// configures a long list.
var staticBackoff = []time.Duration{
	5 * time.Second,
	5 * time.Second,
	10 * time.Second,
	20 * time.Second, // held here: at 60 s a returning controller waited 93 s more (D132)
}

func staticRetryDelay(passNum int) time.Duration {
	if passNum >= len(staticBackoff) {
		return staticBackoff[len(staticBackoff)-1]
	}
	return staticBackoff[passNum]
}

func (c *ControlClient) Run(ctx context.Context, data *DataClient) error {
	// Position within a configured static pass — a pass being every
	// endpoint in order plus one bounded mDNS attempt, computed as passLen
	// below. All three are in-memory only: losing them across a restart is
	// harmless since the file is re-read every attempt anyway, and a fresh
	// process restarting the pass from the top is the documented
	// behaviour, not a bug.
	targetIdx := 0
	targetAttempts := 0
	passNum := 0
	// held: the last dial reached a controller that holds this device
	// pending approval, or refuses its credentials. The ring stays on that
	// state's own pulse across the redial; the orange "disconnected" pulse at
	// the top of each attempt used to cut in for a moment every retry, read
	// as a red/orange flicker. A dial that actually fails shows orange from
	// the failure branch below.
	held := false

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Re-read every attempt, the same contract loadLinkCreds follows for
		// the TLS credential files: a device stuck on a dead endpoint is
		// exactly the one an operator cannot easily restart, so editing the
		// file has to take effect on the very next reconnect, not at
		// process start.
		//
		// A parse/validation error deliberately fails OPEN to mDNS below,
		// same as an absent file: the overriding goal is that a device is
		// never left unable to reach a controller, and that includes a typo
		// in the config it cannot fix itself. This also applies to a pinned
		// mdns:false fleet — a broken file there browses too. TLS
		// verification bounds the blast radius (a browsed-to controller
		// outside the fleet's CA is refused), so the failure mode is a
		// delayed reconnect to the RIGHT controller, not a connection to
		// the wrong one. Revisit if that stops being true.
		static, staticErr := discovery.ConfiguredEndpoints()
		if staticErr != nil {
			log.Printf("[control] Static controller config invalid — using mDNS: %v", staticErr)
		}
		usingStatic := static != nil && len(static.Endpoints) > 0

		// A pass is every configured endpoint in order, plus one bounded
		// mDNS attempt at the end unless the config opts out — the settled
		// resolution order from #106 is "configured list → mDNS, unless
		// mdns:false", collapsed here since the persisted last-known tier
		// is a separate, not-yet-built piece. Meaningless (0) when not
		// usingStatic.
		var passLen int
		if usingStatic {
			passLen = len(static.Endpoints)
			if static.MDNS {
				passLen++
			}
		}

		var server *discovery.ServerInfo
		var dialErr error

		if usingStatic {
			if targetIdx >= passLen {
				// A config edit mid-pass can shrink the list out from under
				// an in-flight index — restart the pass rather than index
				// out of range.
				targetIdx, targetAttempts = 0, 0
			}

			if targetIdx == 0 && targetAttempts == 0 && !held && c.disconnectedCallback != nil {
				// Once per full pass, not once per target: otherwise the
				// ring goes orange during every routine controller restart,
				// which is one endpoint failing, not an outage.
				c.disconnectedCallback()
			}

			if targetIdx < len(static.Endpoints) {
				server = static.Endpoints[targetIdx]
				log.Printf("[control] Static endpoint %d/%d (attempt %d/%d): %s",
					targetIdx+1, passLen, targetAttempts+1, maxStaticAttempts, server.Addr)
			} else {
				// The list is exhausted for this pass: one bounded mDNS
				// browse, never an indefinitely-retrying one — that
				// would park the device there and defeat the point of
				// having somewhere to fall through TO. maxMDNSAttempts (not
				// maxStaticAttempts) below is what keeps this to one try.
				log.Printf("[control] Static list exhausted — one mDNS attempt (%d/%d)",
					targetAttempts+1, maxMDNSAttempts)
				found, err := discovery.FindServerOnce(ctx)
				if err != nil || found == nil {
					dialErr = fmt.Errorf("no controller found via mDNS this round")
				} else {
					server = found
				}
			}
		} else {
			if !held && c.disconnectedCallback != nil {
				c.disconnectedCallback()
			}

			server, dialErr = c.findController(ctx)
		}

		var err error
		var healthy bool
		home := server
		if server != nil {
			dataCtx, cancelData := context.WithCancel(ctx)
			go func() {
				if err := data.Run(dataCtx); err != nil && err != context.Canceled {
					log.Printf("[data] stopped: %v", err)
				}
			}()

			healthy, err = c.connect(ctx, server, data)

			cancelData()
		} else {
			// The bounded mDNS slot came up empty this round — no server to
			// dial, so treat it exactly like any other failed target rather
			// than special-casing "nothing to try." healthy stays false: no
			// connection was even attempted.
			err = dialErr
		}

		// Home did not answer this round, so try the relay once before the
		// next one. Home is always first, and a controller that answered but
		// refused or held this Echo is not gone round.
		// One with another certificate is not home, whatever address it has.
		if err != nil && !healthy && (!errors.Is(err, errRefused) || errors.Is(err, errNotOurs)) && err != errPending &&
			ctx.Err() == nil && !c.Pairing() && !c.reached(home) && relayReady() &&
			(c.wasAway || !c.homeAnswers(false)) { // a controller back from a restart is home
			log.Printf("[relay] home not found (%v) — trying the relay", err)
			relayCtx, cancelRelay := context.WithCancel(ctx)
			go data.Run(relayCtx)
			homeErr := err
			healthy, err = c.connect(ctx, viaRelay, data)
			cancelRelay()
			c.wasAway = c.reached(viaRelay)
			if !c.wasAway {
				// What the ring says is about home, never about the relay.
				log.Printf("[relay] not connected: %v", err)
				err = homeErr
			}
		}

		wasHeld := held
		refused := errors.Is(err, errRefused)
		held = err == errPending || refused
		switch err {
		case errPending:
			// A pairing request is repeated by redialling, and the controller
			// forgets one 30s after its last repeat.
			wait := 30 * time.Second
			if c.Pairing() {
				wait = pairRepeat
			}
			log.Printf("[control] Device pending approval — retrying in %s", wait)
			if usingStatic {
				// The endpoint answered, and registration itself worked —
				// pending-approval is success for discovery purposes.
				// Falling through here would send a device waiting for its
				// own approval off hunting for a different controller.
				targetAttempts, passNum = 0, 0
			}
			if c.pendingCallback != nil {
				c.pendingCallback()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-c.pair.kick:
			case <-time.After(wait):
			}
		default:
			if usingStatic {
				if healthy {
					// A connection that lasted staticHealthyDuration is a
					// real recovery rather than a connect-then-drop flap, so
					// restart the pass at the top and reset the backoff.
					// Without this the device drifts down the list and never
					// climbs back to its preferred endpoint.
					//
					// Test healthy, not err == nil: connect's read loop
					// always exits with an error, so err == nil never fires.
					targetIdx, targetAttempts, passNum = 0, 0, 0
				} else {
					targetAttempts++
					maxAttempts := maxStaticAttempts
					if targetIdx == len(static.Endpoints) {
						maxAttempts = maxMDNSAttempts
					}
					if targetAttempts >= maxAttempts {
						targetAttempts = 0
						targetIdx++
						if targetIdx >= passLen {
							targetIdx = 0
							passNum++
						}
					}
				}
			}

			wait := 5 * time.Second
			if usingStatic {
				wait = staticRetryDelay(passNum)
			}
			// A pairing device asks by redialling, and the controller forgets
			// a request 30s after its last repeat; the static backoff reaches
			// 60s.
			if c.Pairing() {
				wait = pairRepeat
			}
			if err != nil {
				log.Printf("[control] Connection lost: %v — reconnecting in %s", err, wait)
			}
			if refused && c.refusedCallback != nil {
				c.refusedCallback()
			} else if (!usingStatic || wasHeld) && c.disconnectedCallback != nil {
				// The static path already showed this once at the top of
				// the pass; re-showing it here on every single target would
				// reintroduce the per-endpoint flashing the pass-level check
				// above exists to avoid. Except straight after a held
				// state, which skipped the pass-level one.
				c.disconnectedCallback()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-c.pair.kick:
			case <-time.After(wait):
			}
		}
	}
}

// errNotOurs is a TLS answer from something without our controller's
// certificate: a hotel network answering for home's address, or a controller
// whose CA was replaced.
var errNotOurs = errors.New("not our controller's certificate")

// viaRelay stands for the relay where connect takes a controller.
var viaRelay = &discovery.ServerInfo{Host: "relay", Addr: "relay"}

// reached reports whether the last connect to server registered with it, so a
// connection that dropped young is retried at home first.
func (c *ControlClient) reached(server *discovery.ServerInfo) bool {
	c.serverAddrMu.RLock()
	defer c.serverAddrMu.RUnlock()
	return server != nil && c.registeredWith == server
}

// trialMark is there while new firmware is on trial: written by the controller
// as it switches slots, removed by it once this Echo is back (start_server.sh).
// A var for the tests.
var trialMark = "/data/local/etc/echomuse/firmware.trial"

func firmwareOnTrial() bool {
	_, err := os.Stat(trialMark)
	return err == nil
}

// homeCheckEvery is how often an Echo on the relay looks for home. A var for
// the tests.
var homeCheckEvery = 3 * time.Minute

// watchForHome ends a relay connection once home answers again, so an Echo
// that never left, and went round only because its controller restarted, does
// not stay on it. Home has to prove itself with our controller's certificate,
// and nobody may be using the Echo. The redial tries home first.
func (c *ControlClient) watchForHome(done <-chan struct{}, data *DataClient, conn *websocket.Conn) {
	// Back here soon after leaving means home answered and did not take us.
	every := homeCheckEvery
	if time.Since(time.Unix(0, c.wentHome.Load())) < 5*homeCheckEvery {
		every *= 10
	}
	t := time.NewTicker(every)
	defer t.Stop()
	idle := func() bool { return data.Quiet() && !c.ShellActive() } // an update runs over a shell
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if idle() && c.homeAnswers(true) && idle() {
				c.wentHome.Store(time.Now().UnixNano())
				log.Printf("[relay] home answers — going back")
				conn.Close()
				return
			}
		}
	}
}

// homeAnswers reports whether our controller answers, with its certificate, at
// an address we know. With browse, mDNS is asked too when none of them does:
// home's address can change while we are away.
func (c *ControlClient) homeAnswers(browse bool) bool {
	creds := loadLinkCreds()
	if creds.tlsConf == nil {
		return false
	}
	isHome := func(s *discovery.ServerInfo) bool {
		if s == nil || s.TLSPort == 0 {
			return false
		}
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: creds.tlsConf}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(s.Host, strconv.Itoa(s.TLSPort)))
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}
	var at []*discovery.ServerInfo
	if static, err := discovery.ConfiguredEndpoints(); err == nil && static != nil {
		at = append(at, static.Endpoints...)
	}
	last, saved := c.lastKnownServer(), discovery.LoadHome(homePath)
	if last != nil {
		at = append(at, last)
	}
	if saved != nil && (last == nil || *saved != *last) {
		at = append(at, saved)
	}
	for _, s := range at {
		if isHome(s) {
			return true
		}
	}
	if !browse {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := browseOnce(ctx)
	return err == nil && isHome(s)
}

// onRelayConfig stores or removes the relay settings and answers with this
// Echo's public key. Only over the pinned-CA link.
func (c *ControlClient) onRelayConfig(raw json.RawMessage) {
	c.connMu.Lock()
	secure := c.connTLS
	c.connMu.Unlock()
	if !secure {
		log.Printf("[relay] settings ignored: this link is not TLS")
		return
	}
	var msg struct {
		Enabled bool `json:"enabled"`
		relay.Config
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	if !msg.Enabled {
		if err := relay.Save(relay.ConfigPath, nil); err != nil {
			log.Printf("[relay] could not switch off: %v", err)
		}
		return
	}
	key, err := relay.PublicKey(relay.KeyPath)
	if err == nil {
		err = relay.Save(relay.ConfigPath, &msg.Config)
	}
	if err != nil {
		log.Printf("[relay] could not store settings: %v", err)
		return
	}
	if err := c.writeJSON(map[string]string{"type": "relay_key", "key": key}); err != nil {
		log.Printf("[relay] could not send our key: %v", err)
	}
}

// Seams for the tests. homePath keeps the controller this Echo last registered
// with over TLS, so a restart at home does not depend on one mDNS round.
var (
	homePath   = discovery.HomePath
	browseOnce = discovery.FindServerOnce
	reachable  = probeTCP
)

// findController is one discovery round when no static list is configured:
// the last-known controller if it answers, else one mDNS browse. A round that
// finds nothing returns an error, and Run waits and comes back here, so the
// last-known address is tried again every round (#1081).
//
// It used to fall into discovery.FindServer, which browses forever. One
// failed probe mid-outage then parked the device on mDNS for good, and mDNS
// is often what a router restart leaves broken, so an Echo whose controller
// came back at the same address stayed orange until power-cycled.
//
// The last-known address speeds up ordinary reconnects, and after a WiFi
// network change it's what makes a controller on a different subnet
// reachable at all (multicast rarely crosses subnets, so mDNS alone would
// fail the change's reconnect gate and revert a working network). The probe
// targets the plain port — it's a reachability check, not a plane choice;
// connect() re-decides ws vs wss every dial.
func (c *ControlClient) findController(ctx context.Context) (*discovery.ServerInfo, error) {
	server := c.lastKnownServer()
	saved := false
	// Only with a CA, which proves whoever answers there, and never while
	// pairing, which may be with another controller.
	if server == nil && loadLinkCreds().tlsConf != nil && !c.Pairing() {
		if c.savedFailed {
			c.savedFailed = false
		} else if server = discovery.LoadHome(homePath); server != nil {
			saved = true
		}
	}
	if server != nil && server.TLSPort == 0 && loadLinkCreds().tlsConf != nil {
		// CA installed but the cached endpoint predates the controller's TLS
		// listener (e.g. controller upgraded, or an approval just installed
		// credentials, mid-run). One fresh browse so the tls_port TXT is
		// picked up; keep the cached endpoint if mDNS fails — after a WiFi
		// change the controller can sit on another subnet where multicast
		// doesn't reach.
		if found, err := browseOnce(ctx); err == nil && found != nil {
			server = found
		}
	}
	if server != nil && reachable(server.Addr, 3*time.Second) {
		log.Printf("[control] Last-known controller %s reachable — skipping mDNS", server.Addr)
		c.savedFailed = saved // until it registers
		return server, nil
	}
	if c.wasAway && time.Since(time.Unix(0, c.wentHome.Load())) > time.Minute && relayReady() {
		// Still away, most likely: back to the relay without a browse. One that
		// fails clears wasAway, and watchForHome browses once connected. Having
		// just left because home answered, browse: its address may be new.
		return nil, fmt.Errorf("home's last address does not answer")
	}
	found, err := browseOnce(ctx)
	if err != nil || found == nil {
		return nil, fmt.Errorf("no controller found via mDNS this round")
	}
	return found, nil
}

// staticHealthyDuration is how long a connection has to stay up before Run
// treats it as a genuine recovery rather than a connect-then-drop flap. Set
// comfortably above one keepalive round trip (wsPingInterval, 20s) so a
// connection that resets the pass/backoff state has actually proven itself,
// not just completed a handshake before dying again.
const staticHealthyDuration = 30 * time.Second

// connect dials server and runs the control-plane read loop until it exits.
// The bool return reports whether the connection stayed up at least
// staticHealthyDuration before that happened — false at every early return
// (a dial failure, a registration error, errPending: nothing before
// c.connectedCallback fires counts as "connected" yet), computed for real
// only at the read loop's exit, the one place a healthy connection can
// still end up back here.
func (c *ControlClient) connect(ctx context.Context, server *discovery.ServerInfo, data *DataClient) (bool, error) {
	c.serverAddrMu.Lock()
	c.registeredWith = nil // about this dial only, or a later failure reads as home
	c.serverAddrMu.Unlock()
	var connectedAt time.Time

	// Credentials are re-read on every dial: an approval installs them
	// mid-run, and the very next reconnect should pick them up without a
	// restart.
	creds := loadLinkCreds()
	pairing := c.Pairing()
	plan := dialPlan(creds.holdsCA(), creds.tlsPortFor(server.TLSPort), pairing)
	if server == viaRelay {
		// Only ever TLS, and never to pair: a plain dial must not leave home.
		pairing, plan = false, []dialAttempt{{tls: true}}
	}
	if len(plan) == 0 {
		// A CA and no wss to dial: plain would be a downgrade (pairing.go).
		// Say which cause, as this line is what a support bundle shows.
		if creds.tlsConf == nil {
			return false, fmt.Errorf("CA file unusable — not dialling plain; hold the action button 7s to pair")
		}
		return false, fmt.Errorf("CA installed but %s advertises no tls_port — not dialling plain; hold the action button 7s to pair", server.Addr)
	}

	var conn *websocket.Conn
	var baseURL string
	var attempt dialAttempt
	var err error
	for i, a := range plan {
		baseURL = "ws://" + server.Addr
		if a.tls {
			baseURL = "wss://" + net.JoinHostPort(server.Host, strconv.Itoa(server.TLSPort))
		}
		if server == viaRelay {
			baseURL = relay.BaseURL
		}
		log.Printf("[control] Connecting to %s", baseURL)
		dialer, derr := creds.dialerFor(baseURL)
		if derr != nil {
			return false, derr
		}
		conn, _, err = dialer.DialContext(ctx, baseURL+"/control", creds.headerFor(baseURL))
		if err == nil {
			attempt = a
			break
		}
		if i < len(plan)-1 {
			log.Printf("[control] %s failed: %v — pairing, trying plain", baseURL, err)
		}
	}
	if err != nil {
		if refusedByTLS(err) {
			return false, fmt.Errorf("%w: %w: %v", errRefused, errNotOurs, err)
		}
		return false, err
	}
	defer conn.Close()

	// Store base URL for outbound shell connections + the discovered
	// server for the reconnect fast path.
	c.serverAddrMu.Lock()
	c.serverBaseURL = baseURL
	if server != viaRelay { // home is what the next search should start from
		c.lastServer = server
	}
	c.serverAddrMu.Unlock()

	reg := map[string]interface{}{
		"type":      "register",
		"device_id": c.deviceID,
		"version":   Version,
		// Capabilities, not version strings, are how the controller decides
		// what a device can be asked to do. A version comparison has to encode
		// knowledge of our release history in the controller and gets it wrong
		// the first time someone runs a dev build; a capability is the device
		// stating what it implements. "oww_shadow" says this firmware can score
		// the wake word locally (internal/wakeword/shadow) — the controller
		// uses it to decide whether owwOnDevice is even offerable, so an older
		// device shows "needs newer firmware" rather than a toggle that
		// silently does nothing.
		"capabilities": capabilities(),
		// Why the ambient light sensor is or is not available. A capability
		// list says WHAT a device has; when the answer is "nothing", nobody
		// can tell an absent chip from an unbound driver without a shell
		// session on the user's own hardware — which is exactly where #90
		// got stuck, twice, because the reason is written only to a log file
		// the support bundle does not collect. Costs one small object per
		// registration.
		"ambient_light_status": als.Report(),
		// Which userspace this firmware booted on — see internal/platform.
		//
		// On REGISTRATION and not the stats tick, which is where it was first
		// put and where it was useless: its consumer is the payload reconcile,
		// which runs the moment a device connects, ~30s before the first stats
		// report. So the field resolved to "unknown" exactly when it was
		// asked, the controller pushed Android payloads at an emOS device, and
		// each one sat for the full 120s transfer timeout waiting for a
		// TRANSFER_OK that a write into Magisk's absent overlay can never
		// send. Measured on EFF, 2026-09-04: 240s across two attempts.
		//
		// It belongs here anyway. This is a static property of the boot, known
		// before the network is up, exactly like ambient_light_status above —
		// nothing about it needs re-reporting every 30 seconds.
		"base_os": platform.Base(),
		// Which board detection matched (pkg/board), "unknown" when none did.
		// The controller names the model in Home Assistant from it.
		"board": board.IDOf(board.Current()),
	}
	// The running kernel, `uname -m` and `uname -r`. Generic across boards, and
	// on biscuit the only thing that separates emOS on FireOS 5's 64-bit
	// kernel from emOS on FireOS 6's 32-bit one. Unread by older controllers,
	// so safe to add unnegotiated; omitted if uname fails.
	// Asking to pair (pairing.go). On a plain dial the controller refuses
	// the connection but records the request; after an approval it admits it.
	if attempt.pairing {
		reg["pairing"] = true
	}
	if m, r := platform.Kernel(); m != "" {
		reg["kernel_arch"] = m
		reg["kernel_release"] = r
	}
	// Flash wear and how this boot started (platform/health.go): static for
	// the boot, so here and not on the stats tick. boot_id lets the controller
	// keep one row per boot rather than per redial. Each is omitted when
	// unreadable, which older controllers ignore and newer ones store as NULL.
	if id := platform.BootID(""); id != "" {
		reg["boot_id"] = id
	}
	if r := platform.BootReason(""); r != "" {
		reg["boot_reason"] = r
	}
	// This firmware is on trial (start_server.sh): the controller has to say
	// it is reachable or the old slot comes back. Older controllers ignore it.
	if firmwareOnTrial() {
		reg["firmware_trial"] = true
	}
	if e := platform.ReadEmmc(""); e != nil {
		reg["emmc"] = e
	}
	// Resolved fresh per registration: a cached-at-startup value goes stale
	// after a WiFi change, and if the process started while the network was
	// down (e.g. wifi.RecoverIfPending bouncing WiFi) it cached 127.0.0.1
	// forever. Omitted on failure so the controller falls back to the WS
	// peer address.
	if ip := getLocalIP(); ip != "127.0.0.1" {
		reg["ip"] = ip
	}
	regBytes, _ := json.Marshal(reg)
	// Send register BEFORE publishing conn — prevents concurrent SendButton /
	// SendMuteState from racing this write on the same gorilla conn.
	if err := conn.WriteMessage(websocket.TextMessage, regBytes); err != nil {
		return false, err
	}

	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var first controlMessage
	if err := conn.ReadJSON(&first); err != nil {
		return false, err
	}
	conn.SetReadDeadline(time.Time{})

	switch first.Type {
	case "pending":
		return false, errPending
	case "refused":
		return false, errRefused
	case "ack":
		// The controller tells us what IT can do here. Recorded before conn
		// is published, so a caller reading it can never see a stale set
		// from the previous connection.
		c.setFeatures(first.Features)
		// ...and what time it is. Deliberately AFTER the connection exists,
		// so nothing a connection depends on can depend on this: TLS keeps
		// verifying against the build-time clamp, which is there precisely
		// because the clock cannot be trusted at dial time.
		//
		// Every reconnect is the refresh. Once the clock is right the
		// threshold makes this a no-op, so it costs a comparison.
		if clock.ShouldStep(time.Now(), first.TimeMs) {
			if err := clock.Step(first.TimeMs); err != nil {
				// Not fatal, and not retried: a device that cannot set its
				// own clock still does everything else, and the only cost is
				// log lines that do not line up with the controller's.
				log.Printf("[clock] could not set the clock from the controller: %v", err)
			} else {
				log.Printf("[clock] stepped to %s (from the controller)",
					time.Now().Format(time.RFC3339))
			}
		}
	default:
		return false, fmt.Errorf("unexpected first message: %s", first.Type)
	}

	log.Printf("[control] Registered as %s (version %s)", c.deviceID, Version)
	c.serverAddrMu.Lock()
	c.registeredWith = server
	c.serverAddrMu.Unlock()
	c.pair.linked(attempt.tls)
	if server != viaRelay {
		c.savedFailed, c.wasAway = false, false
		if attempt.tls && server.TLSPort != 0 {
			if err := discovery.SaveHome(homePath, server); err != nil {
				log.Printf("[control] could not keep the controller's address: %v", err)
			}
		}
	}

	// Handshake complete — now safe to publish conn for concurrent use.
	// done is closed when this connection exits, stopping the pong ticker.
	done := make(chan struct{})
	defer close(done)

	c.connMu.Lock()
	c.conn = conn
	c.connTLS = attempt.tls
	c.connMu.Unlock()
	defer func() {
		c.connMu.Lock()
		c.conn = nil
		c.connTLS = false
		c.connMu.Unlock()
	}()

	if c.connectedCallback != nil {
		c.connectedCallback()
	}
	connectedAt = time.Now()
	data.NotifyReady(baseURL)

	// Keepalive — same mechanism as the data client (see wsPingInterval in
	// data.go). The app-level "pong" keeps the controller's last_seen fresh;
	// the WS ping/pong + read deadline is what detects a half-open socket.
	// Both error paths close the conn: a returning ticker goroutine that left
	// the conn open left the read loop wedged forever on a dead TCP path.
	conn.SetReadDeadline(time.Now().Add(wsPongWait))
	c.lastRx.Store(time.Now().UnixNano())
	conn.SetPongHandler(func(string) error {
		c.lastRx.Store(time.Now().UnixNano())
		conn.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})

	go func() {
		ticker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := c.writeJSON(map[string]string{"type": "pong"}); err != nil {
					log.Printf("[control] keepalive pong failed: %v — closing connection", err)
					conn.Close()
					return
				}
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait)); err != nil {
					log.Printf("[control] keepalive ping failed: %v — closing connection", err)
					conn.Close()
					return
				}
			}
		}
	}()

	if server == viaRelay {
		go c.watchForHome(done, data, conn)
	}

	for {
		var raw json.RawMessage
		if err := conn.ReadJSON(&raw); err != nil {
			return time.Since(connectedAt) >= staticHealthyDuration, err
		}
		c.lastRx.Store(time.Now().UnixNano())
		conn.SetReadDeadline(time.Now().Add(wsPongWait))

		var peek struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &peek); err != nil {
			continue
		}

		switch peek.Type {
		case "leds":
			var msg struct {
				LEDs      json.RawMessage `json:"leds"`
				Listening *bool           `json:"listening"`
			}
			if err := json.Unmarshal(raw, &msg); err == nil && c.ledCallback != nil {
				var leds []led.Led
				if err := json.Unmarshal(msg.LEDs, &leds); err == nil {
					c.ledCallback(leds, msg.Listening)
				}
			}

		case "led_anim":
			// Device-rendered ring animation — the device animates locally
			// until a newer led_anim/leds message replaces it (or its TTL
			// dead-man expires). The raw anim object is forwarded opaquely;
			// the server package owns the schema.
			var msg struct {
				Anim json.RawMessage `json:"anim"`
			}
			if err := json.Unmarshal(raw, &msg); err == nil && c.ledAnimCallback != nil {
				c.ledAnimCallback(msg.Anim)
			}

		case "mic_start":
			if c.micStartCallback != nil {
				var msg controlMessage
				_ = json.Unmarshal(raw, &msg)
				c.micStartCallback(msg.LockMic, msg.micTimeout())
			}

		case "mic_stop":
			if c.micStopCallback != nil {
				c.micStopCallback()
			}

		// beam_lock/beam_unlock: controller-driven beamformer control for the
		// continuous wake stream. Sent at wake detection (lock onto the
		// speaker's perimeter mic mid-utterance, no stream restart) and at
		// turn end (back to ch6 omni for wake listening).
		case "beam_lock":
			if c.beamLockCallback != nil {
				c.beamLockCallback(true)
			}

		case "beam_unlock":
			if c.beamLockCallback != nil {
				c.beamLockCallback(false)
			}

		case "volume_set":
			// Controller forwarding a volume command from HA (MediaPlayerCommandRequest).
			// level is an integer in the device's native tinymix range, capped
			// at the codec's unity gain — see internal/server/volume.go.
			var msg struct {
				Level int `json:"level"`
			}
			if err := json.Unmarshal(raw, &msg); err == nil && c.volumeSetCallback != nil {
				c.volumeSetCallback(msg.Level)
			}

		case "config":
			var msg config.ConfigMessage
			if err := json.Unmarshal(raw, &msg); err == nil {
				cfg := config.Get()
				before := cfg.Snapshot()
				cfg.Apply(msg)
				config.RecordReceived(raw)
				// Persisted here rather than through OnConfigApplied,
				// because emOS's init reads the file and the firmware only
				// ever writes it — there is no in-process consumer for a
				// callback to serve, and a callback nobody registers is a
				// feature that silently does nothing. Absent field means the
				// controller said nothing about it, which must not be read as
				// "remove"; hence the pointer.
				if msg.ConsolePassword != nil {
					changed, err := config.WriteConsolePassword(*msg.ConsolePassword)
					if err != nil {
						log.Printf("[control] Console password: %v", err)
					} else if changed {
						log.Printf("[control] Console password %s",
							map[bool]string{true: "set", false: "cleared"}[*msg.ConsolePassword != ""])
					}
				}
				// Same shape and the same reasons: a pointer so zero can
				// mean "no timeout" rather than "not mentioned", written to
				// disk for init, never acted on here.
				if msg.ConsoleTimeoutMin != nil {
					changed, err := config.WriteConsoleTimeout(*msg.ConsoleTimeoutMin)
					if err != nil {
						log.Printf("[control] Console timeout: %v", err)
					} else if changed {
						if *msg.ConsoleTimeoutMin == 0 {
							log.Printf("[control] Console timeout cleared")
						} else {
							log.Printf("[control] Console timeout %dm", *msg.ConsoleTimeoutMin)
						}
					}
				}
				// SSH, the same way: files for init. Keys before the flag, so
				// turning both on in one push never finds the flag first.
				if msg.SSHAuthorizedKeys != nil {
					if changed, err := config.WriteSSHKeys(*msg.SSHAuthorizedKeys); err != nil {
						log.Printf("[control] SSH keys refused: %v", err)
					} else if changed {
						log.Printf("[control] SSH keys updated")
					}
				}
				if msg.SSHEnabled != nil {
					if changed, err := config.WriteSSHEnabled(*msg.SSHEnabled); err != nil {
						log.Printf("[control] SSH: %v", err)
					} else if changed {
						log.Printf("[control] SSH %s", map[bool]string{true: "on", false: "off"}[*msg.SSHEnabled])
					}
				}
				// What moved, not a fixed pair of fields: printing only the
				// two thresholds read as "only two keys applied" (#1334).
				log.Printf("[control] Config applied: %s", config.ChangeSummary(before, cfg.Snapshot()))
				if c.configAppliedCallback != nil {
					c.configAppliedCallback(msg)
				}
				// After the callback, so anything it applies is in the report.
				if err := cfg.WriteReport(); err != nil {
					log.Printf("[control] config report: %v", err)
				}
			}

		case "relay_config":
			c.onRelayConfig(raw)

		case "shell_open":
			// Controller is requesting a shell session.
			// Dial outbound to ws://controller/shell/{device_id} and pipe sh stdio.
			// pty:true (dashboard terminal) requests an interactive PTY session;
			// absent (programmatic sessions — OTA transfers, _shell_run) keeps
			// the plain pipe, whose unechoed, prompt-free output those callers
			// parse.
			var shellMsg struct {
				Pty bool `json:"pty"`
			}
			_ = json.Unmarshal(raw, &shellMsg)
			log.Printf("[control] shell_open received (pty=%v) — dialling controller shell endpoint", shellMsg.Pty)
			c.shellMu.Lock()
			if c.shellCancel != nil {
				// Close any existing session first
				c.shellCancel()
			}
			shellCtx, shellCancel := context.WithCancel(ctx)
			c.shellCancel = shellCancel
			c.shellMu.Unlock()

			c.serverAddrMu.RLock()
			baseURL := c.serverBaseURL
			c.serverAddrMu.RUnlock()

			go c.runShellSession(shellCtx, baseURL, shellMsg.Pty)

		case "shell_close":
			log.Printf("[control] shell_close received — closing shell session")
			c.shellMu.Lock()
			if c.shellCancel != nil {
				c.shellCancel()
				c.shellCancel = nil
			}
			c.shellMu.Unlock()

		case "wifi_change":
			// Safe network switch (see internal/wifi). The executor owns
			// the whole sequence device-side — this connection is about to
			// die when the network flips.
			//
			// ssid_hex carries the SSID's exact bytes, which is the only way
			// to name a network whose SSID is not valid UTF-8 (any 0–32
			// octets are valid). An older controller sends only ssid, whose
			// UTF-8 bytes are the SSID for every name it could offer. A
			// malformed ssid_hex becomes an empty SSID, which the change
			// refuses with a reason rather than guessing.
			var msg struct {
				SSID    string `json:"ssid"`
				SSIDHex string `json:"ssid_hex"`
				PSK     string `json:"psk"`
			}
			if err := json.Unmarshal(raw, &msg); err == nil && c.wifiChangeCallback != nil {
				ssid := []byte(msg.SSID)
				if msg.SSIDHex != "" {
					ssid, _ = hex.DecodeString(msg.SSIDHex)
				}
				log.Printf("[control] wifi_change received (ssid=%q)", msg.SSID)
				c.wifiChangeCallback(ssid, msg.PSK)
			}

		case "wifi_commit":
			// Controller acknowledged a successful change — finalise it.
			if c.wifiCommitCallback != nil {
				c.wifiCommitCallback()
			}

		case "wifi_scan":
			if c.wifiScanCallback != nil {
				c.wifiScanCallback()
			}

		// Private-listening sessions (docs/listening.md). A message about a
		// session that is not the open one is ignored further down, by the
		// gate: it is a late message about a session already gone.
		case "listen_ack", "listen_close":
			var msg controlMessage
			if err := json.Unmarshal(raw, &msg); err == nil && msg.Session != 0 && c.listenCallback != nil {
				c.listenCallback(peek.Type, msg.Session)
			}

		case "play_cue":
			// A cue requested by the controller (#120): the wake sound for a
			// wake outside a private-listening session, sent once it has won
			// arbitration.
			var cueMsg struct {
				Cue string `json:"cue"`
			}
			if err := json.Unmarshal(raw, &cueMsg); err == nil && c.playCueCallback != nil {
				c.playCueCallback(cueMsg.Cue)
			}

		case "identify":
			// "Which Echo is this?" from the dashboard: the device takes the
			// whole ring for a fixed time of its own (identify_ring). No payload
			// and no duration, so a controller cannot hold the ring open.
			if c.identifyCallback != nil {
				c.identifyCallback()
			}

		case "sendspin_token_request":
			var reply map[string]any
			if c.sendspinTokenCallback != nil {
				reply = c.sendspinTokenCallback()
			}
			if reply == nil {
				reply = map[string]any{"error": "sendspin is off"}
			}
			reply["type"] = "sendspin_token"
			c.writeJSON(reply)

		case "speaker_flush":
			// Barge-in: controller detected the wake word during TTS
			// playback and wants the buffered audio cut immediately.
			log.Printf("[control] speaker_flush received — discarding buffered playback")
			if c.speakerFlushCallback != nil {
				c.speakerFlushCallback()
			}

		case "music_flush":
			// The user genuinely stopped or paused. A voice turn must NOT
			// send this — it ducks instead, which is the whole reason the
			// music plane is separate. Flushing discards the buffered audio
			// that makes ducking instant, and on a non-seekable stream that
			// audio is gone for good.
			log.Printf("[control] music_flush received — discarding buffered music")
			if c.musicFlushCallback != nil {
				c.musicFlushCallback()
			}

		case "duck":
			// Duck the music under a voice turn. Sent at turn start and
			// released at turn end; the DEPTH is config (duckDb), so it can
			// be tuned by ear in a real room without a firmware push.
			var msg struct {
				On bool `json:"on"`
			}
			if err := json.Unmarshal(raw, &msg); err == nil && c.duckCallback != nil {
				c.duckCallback(msg.On)
			}

		case "ping":
			// Echo the controller's sequence id so it can pair the reply
			// with the send it timed. RTT is measured entirely
			// controller-side against one monotonic clock; the device's
			// wall clock is never sent (Echos boot with bogus clocks
			// pre-NTP, the same reason TLS verification is clamped to
			// build time). `mono` is the device's MONOTONIC time, which is
			// what lets the controller map a wake's capture instant onto
			// its own clock. Without an id, the unsolicited keepalive
			// pongs below are indistinguishable from replies and would be
			// paired with whatever ping happened to be outstanding.
			var ping struct {
				ID json.RawMessage `json:"id"`
			}
			if err := json.Unmarshal(raw, &ping); err == nil && len(ping.ID) > 0 {
				c.writeJSON(map[string]any{"type": "pong", "id": ping.ID,
					"mono": MonoMs(time.Now())})
			} else {
				c.writeJSON(map[string]string{"type": "pong"})
			}

		case "pong":
			// ignore

		default:
			log.Printf("[control] Unknown message type: %s", peek.Type)
		}
	}
}

// Shell input frame types (PTY sessions only). The dashboard sends framed
// binary messages; the controller proxies them verbatim. Plain-pipe
// sessions receive raw unframed bytes, as before.
const (
	shellFrameStdin  = 0x00 // payload: raw stdin bytes
	shellFrameResize = 0x01 // payload: cols uint16 BE, rows uint16 BE
)

// runShellSession dials the controller's /shell/{device_id} endpoint,
// spawns sh, and pipes its stdio bidirectionally until ctx is cancelled
// or the connection drops.
//
// pty=true attaches sh to a pseudo-terminal (interactive mksh: prompt,
// line editing, job control, SIGWINCH) and expects framed input; the
// ?pty=1 query tells the controller which mode was actually established
// so the dashboard can match its framing. pty=false is the legacy raw
// pipe used by programmatic sessions. If PTY allocation fails, the
// session falls back to the pipe so a shell is always available.
func (c *ControlClient) runShellSession(ctx context.Context, baseURL string, pty bool) {
	c.shellsLive.Add(1)
	defer c.shellsLive.Add(-1)
	var master, slave *os.File
	if pty {
		var err error
		master, slave, err = openPty()
		if err != nil {
			log.Printf("[shell] PTY allocation failed (%v) — falling back to pipe", err)
			pty = false
		}
	}

	shellURL := baseURL + "/shell/" + c.deviceID
	if pty {
		shellURL += "?pty=1"
	}
	log.Printf("[shell] Connecting to controller: %s", shellURL)

	creds := loadLinkCreds()
	dialer, err := creds.dialerFor(baseURL)
	var conn *websocket.Conn
	if err == nil {
		conn, _, err = dialer.DialContext(ctx, shellURL, creds.headerFor(baseURL))
	}
	if err != nil {
		log.Printf("[shell] Failed to connect to controller: %v", err)
		if master != nil {
			master.Close()
			slave.Close()
		}
		return
	}
	defer conn.Close()

	log.Printf("[shell] Connected — spawning sh (pty=%v)", pty)

	cmd := exec.CommandContext(ctx, "/system/bin/sh")

	// output is the fd read for shell output; input the fd written for
	// stdin — the PTY master serves as both.
	var output io.Reader
	var input io.WriteCloser

	if pty {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.Env = append(os.Environ(), "TERM=xterm-256color")
		// New session with the PTY slave (child fd 0) as controlling TTY —
		// this is what gives mksh an interactive terminal.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		output = master
		input = master
	} else {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			log.Printf("[shell] StdinPipe: %v", err)
			return
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			log.Printf("[shell] StdoutPipe: %v", err)
			return
		}
		cmd.Stderr = cmd.Stdout // merge stderr into stdout
		output = stdout
		input = stdin
	}

	if err := cmd.Start(); err != nil {
		log.Printf("[shell] cmd.Start: %v", err)
		if master != nil {
			master.Close()
			slave.Close()
		}
		return
	}
	if pty {
		// Child holds its own slave fd now; keeping ours open would stop
		// the master from ever reading EOF after the shell exits.
		slave.Close()
	}

	done := make(chan struct{})

	// shell output → WebSocket
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := output.Read(buf)
			if n > 0 {
				if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					log.Printf("[shell] write to WS: %v", werr)
					break
				}
			}
			if err != nil {
				break
			}
		}
	}()

	// WebSocket → shell input (framed in PTY mode, raw in pipe mode)
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			if !pty {
				if _, err := input.Write(data); err != nil {
					return
				}
				continue
			}
			if len(data) == 0 {
				continue
			}
			switch data[0] {
			case shellFrameStdin:
				if _, err := input.Write(data[1:]); err != nil {
					return
				}
			case shellFrameResize:
				if len(data) >= 5 {
					cols := binary.BigEndian.Uint16(data[1:3])
					rows := binary.BigEndian.Uint16(data[3:5])
					if err := setWinsize(master, cols, rows); err != nil {
						log.Printf("[shell] TIOCSWINSZ: %v", err)
					}
				}
			}
		}
		input.Close()
	}()

	// Wait for shell exit, ctx cancel, or connection drop
	select {
	case <-done:
	case <-ctx.Done():
	}

	cmd.Process.Kill()
	cmd.Wait()
	if master != nil {
		master.Close()
	}
	log.Println("[shell] Session closed")
}

// capabilities is what this firmware implements, negotiated by capability
// rather than by version so the controller needs no knowledge of our release
// history (see CLAUDE.md). "ambient_light" is conditional on the hardware
// actually having a readable sensor — the controller advertises an HA entity
// off the back of it, and an entity that can never produce a reading is worse
// than no entity at all.
func capabilities() []string {
	// "audio_mix": this firmware holds music on its own plane and mixes it
	// with voice at the ALSA write, so the controller can duck instead of
	// pausing. Without it the controller must keep the pause/resume path —
	// a device that cannot mix would simply never play the 0x04 stream.
	//
	// "oww_trigger": this firmware can act on its own wake detection, not
	// just report it. It is separate from "oww_shadow" on purpose — shadow
	// shipped first and there are devices in the field announcing it that
	// cannot trigger, so offering them owwOnDevice="on" would produce a
	// device that scores, stays silent, and looks broken. Announcing a
	// capability the firmware has, rather than inferring one from a version
	// string, is the rule the whole registration follows.
	// "aec_hw_ref": this firmware can take the AEC far-end reference from a
	// hardware playback loopback in the mic capture itself, and detects at
	// runtime whether the board provides one — falling back to the software
	// tap at the ALSA write when it does not. It gates the AEC delay
	// control: that slider compensates write-to-ear latency for the
	// software tap, and on the hardware path there is nothing to
	// compensate, so leaving it live offers a knob that does nothing.
	//
	// Announced statically, like every other entry, because it describes
	// the FIRMWARE. Whether the reference was actually found is a runtime
	// answer and rides the stats report as aecRef — the same "could it" vs
	// "is it" split as oww_shadow against shadow.active, and for the same
	// reason: proving ch8 is a loopback needs the speaker to have played,
	// which has not happened at registration.
	//
	// "oww_local_only": this firmware can listen privately — score locally
	// and send nothing until its own wake word fires (docs/listening.md).
	// Whether it IS doing so is listen_state, for the aec_hw_ref reason: it
	// depends on the scorer loading and on the controller's features, neither
	// known at registration.
	//
	// "output_chain": this firmware can run the speaker output chain (EQ,
	// bass guard, limiter) itself, at the ALSA write. It runs it only when
	// the controller's ack carries the same feature, which is the controller
	// saying it has stopped: either half alone keeps the old path, and both
	// together must never process the same audio twice.
	//
	// "wake_cue": this firmware can play its own wake confirmation (#120).
	// Without it the dashboard shows the toggle disabled, since a switch that
	// saves and makes no sound fails the person it exists for.
	//
	// "volume_cue": this firmware can play a physical-button volume preview
	// at the new level, and suppress it while voice or music is audible.
	// "wake_mic": this firmware reads `wakeMic` and can listen for the wake
	// word on a perimeter mic when the centre one is dead (#705).
	// "wake_word_off": this firmware honours wakeWordEnabled=false (#286),
	// so a crossing opens no session. Without it the controller declines
	// HA's "No wake word" for a privately listening Echo, which would
	// otherwise keep sending audio on every wake until the close arrived.
	//
	// "remote_volume_arc": this firmware can show the existing cyan level arc
	// for live remote volume changes when remoteVolumeArc is enabled. The
	// setting is off by default, and boot-time volume restore stays silent.
	// "response_level": this firmware can apply the configured relative gain
	// to the voice plane before it is mixed with music (#636).
	//
	// "stock_sound": this firmware voices this board's speaker (#229) and
	// keeps the bass guard on while it does, whatever bassGuardEnabled says,
	// so the dashboard hides that switch. Only on a board with a Voicing; the
	// jack still gets the plain chain.
	//
	// "pairing": this firmware asks to pair itself when its owner holds the
	// action button 7 s while not on the encrypted link (pairing.go).
	// Without it the controller offers the admin a Pair action instead,
	// since the device cannot ask.
	//
	// "ble_connect": this firmware can hold Bluetooth LE connections for the
	// controller and speak GATT over them (#656), exchanging requests and
	// results as ble-gatt frames on the data plane. It does so only against
	// a controller announcing the same feature, and only while
	// bleProxyConnections is on.
	//
	// "identify_ring": this firmware handles the identify message (#860) by
	// taking the whole ring for 30 s, above turns, replies, the mute ring and
	// the volume arc. There is no fallback on a firmware without it: the
	// dashboard shows the control disabled. The mute button's own LED is a
	// separate GPIO and keeps showing mute.
	//
	// "sendspin": this firmware can be a Sendspin player (internal/sendspin),
	// switched by sendspinEnabled. Whether it is running, and paired, is the
	// sendspin status, for the aec_hw_ref reason.
	//
	// "playback_start": this firmware reports when a voice stream begins
	// playing (playback_started), rather than leaving the controller to
	// estimate that moment from the first period it put on the socket — an
	// estimate that leads the speaker by up to the prime window (#203). Only
	// this side knows: the first period written to ALSA is the instant the
	// barge-in threshold keys off and the level tap the meter ring renders is
	// read. Old controllers ignore the message and keep estimating.
	//
	// "wake_word_2": this firmware scores a second wake word (owwModel2,
	// owwThreshold2) on the same features and names the model that fired on
	// oww_wake (#112). Without it the dashboard offers no second word (unless
	// the controller scores the wake word) and says the firmware needs updating.
	//
	// "voice_opus": this firmware decodes voice replies sent as Opus packets
	// (frameTypeVoiceOpus). Without it the controller sends them raw.
	//
	// "wake_clip": this firmware can send the ~2 s of audio before each of its
	// own wakes, when wakeClipUpload is on for this Echo (wakeclip.go). Whether
	// it IS on is listen_state's wakeClips.
	caps := []string{"speaker", "leds", "led_anim", "buttons", "wake_word_2",
		"oww_shadow", "oww_trigger", "button_hold", "audio_mix",
		"aec_hw_ref", "oww_local_only", "output_chain", "wake_cue", "volume_cue", "remote_volume_arc",
		"response_level", "wake_mic", "pairing", "no_speech_timeout_s",
		"wake_word_off", "sendspin", "identify_ring", "playback_start", "wake_clip", "voice_opus", "music_opus", "relay", "ble_connect"}
	if MicUnavailable() == "" {
		caps = append(caps, "mic")
	}
	if board.CurrentLayout().Speaker.Voicing != nil {
		caps = append(caps, "stock_sound")
	}
	if als.Present() {
		caps = append(caps, "ambient_light")
	}
	if thermalReadable() {
		caps = append(caps, "thermal")
	}
	if sshAvailable() {
		caps = append(caps, "ssh")
	}
	return caps
}

func (c *ControlClient) SendButton(event buttons.ButtonClickEvent) {
	log.Printf("[control] SendButton: clickType=%d down=%v heldMs=%d muted=%v", event.ClickType, event.Down, event.HeldMs, event.Muted)
	msg := map[string]interface{}{
		"type":      "button",
		"clickType": int(event.ClickType),
		"down":      event.Down,
		// Absent on a press and on firmware predating this, which the
		// controller must read as "a tap" — an unknown hold time becoming a
		// long press would silently stop the action button starting voice
		// turns on older devices.
		"heldMs": event.HeldMs,
		// Always sent, never omitempty: absent must mean "this firmware does
		// not report it" so the controller can fall back to mute_state, and
		// omitempty would make an unmuted press indistinguishable from that.
		"muted": event.Muted,
		"button": map[string]string{
			"type": string(event.Button.Type),
		},
	}
	if err := c.writeJSON(msg); err != nil {
		log.Printf("[control] SendButton failed: %v", err)
	}
}

// SendMuteState notifies the controller of the current mute state.
// Safe for concurrent use — silently drops if not connected.
func (c *ControlClient) SendMuteState(muted bool) {
	_ = c.writeJSON(map[string]interface{}{
		"type":  "mute_state",
		"muted": muted,
	})
}

// SendAmbientLight reports a SIGNIFICANT change in room light level.
//
// Sent only on a real change (see als.Significant), not on a schedule: the
// steady-state value already rides the ~30s stats report, and this exists for
// the timing — a light switching on should reach Home Assistant now, not up
// to 30 seconds later. Same split as shadow-mode threshold crossings.
//
// Silently dropped if not connected, like the other state reports: a light
// change is not worth blocking on.
func (c *ControlClient) SendAmbientLight(lux int) {
	log.Printf("[als] ambient light changed: %d lux", lux)
	_ = c.writeJSON(map[string]interface{}{
		"type": "ambient_light",
		"lux":  lux,
	})
}

// SendVolumeState notifies the controller of the current volume level
// (0–volumeMax, the raw tinymix ctl 61 index).
// Called on connect (to sync controller state) and after every local change.
// Safe for concurrent use — silently drops if not connected.
func (c *ControlClient) SendVolumeState(level int) {
	_ = c.writeJSON(map[string]interface{}{
		"type":  "volume_state",
		"level": level,
	})
}

// SendLog sends a structured log entry to the controller.
// Safe for concurrent use — silently drops if not connected.
func (c *ControlClient) SendLog(level, message string) {
	_ = c.writeJSON(map[string]string{
		"type":    "log",
		"level":   level,
		"message": message,
	})
}

// SendWifiResult reports the outcome of a wifi_change attempt.
// Safe for concurrent use — silently drops if not connected.
func (c *ControlClient) SendWifiResult(ok bool, ssid, errMsg string) {
	_ = c.writeJSON(map[string]interface{}{
		"type":  "wifi_result",
		"ok":    ok,
		"ssid":  ssid,
		"error": errMsg,
	})
}

// SendPlaybackStarted reports that a voice stream has begun playing: the
// first period of it written to ALSA (#203).
//
// It exists because the controller can only see when audio was SENT — a socket
// write completes near-instantly however slow the link is, and the device
// deliberately holds a new stream until roughly a second is queued
// (primePeriods, pcm_speaker.go) or EOS arrives. So the controller's estimate
// of "the user is hearing this now" leads the speaker by up to the prime
// window; the ALSA write is the only place that knows.
//
// No payload, deliberately. The device's wall clock is not trustworthy before
// NTP, as for every other event reported from here, and a stream id would be
// state this one-message-per-playback report does not need: the device starts
// one stream at a time and reports in that order. Safe for concurrent use —
// silently drops if not connected.
func (c *ControlClient) SendPlaybackStarted() {
	_ = c.writeJSON(map[string]string{"type": "playback_started"})
}

// SendPlaybackStats reports one completed speaker stream: periods played,
// mid-stream underruns, and the delivery-margin fields (buffer low-water
// mark, prime wait, arrival span and worst arrival gap) that say how close
// the stream came to starving even when it did not.
//
// Sent once per TTS response/announcement — not per frame; the controller
// attaches it to the voice turn it just persisted. stats is passed as an
// opaque interface so the speaker package owns the field set and adding a
// metric never has to touch this signature. Safe for concurrent use —
// silently drops if not connected (the stat is diagnostic, not state).
//
// periods/underruns are ALSO sent flat at the top level, duplicating two
// fields of stats. That is deliberate: device firmware and controller are
// released independently, so this firmware must keep working against a
// controller that predates the nested payload. Don't "tidy" the duplication
// away until every controller in the fleet reads stats.
//
// barge, when non-nil, is the on-device scorer's view of the stream:
// {peak, bar, frames} at the barge-in bar (shadow.TakeBargeWindow).
func (c *ControlClient) SendPlaybackStats(periods, underruns uint64, stats interface{},
	barge map[string]interface{}) {
	msg := map[string]interface{}{
		"type":      "playback_stats",
		"periods":   periods,
		"underruns": underruns,
		"stats":     stats,
	}
	if barge != nil {
		msg["barge"] = barge
	}
	_ = c.writeJSON(msg)
}

// SendOwwShadowCross reports that on-device shadow scoring reached the wake
// threshold. It is a report, not a request: the controller correlates it
// against its own detection for the same audio and stores the comparison, and
// nothing on either side triggers a turn from it.
//
// Sent immediately rather than batched onto the 30s stats tick because the
// whole value is in the TIMING — the controller matches it against its own wake
// within a window, and a report that arrives up to 30s late cannot be matched
// to anything. Crossings are rare (a refractory period collapses each utterance
// to one), so this stays far inside the project's per-event cost class.
// ageMs is how long ago the crossing happened, measured on the device's
// monotonic clock: an Echo's wall clock is unreliable before NTP, so an
// absolute device timestamp would be worse than useless.
func (c *ControlClient) SendOwwShadowCross(score float32, ageMs int64) {
	_ = c.writeJSON(map[string]interface{}{
		"type":  "oww_shadow_cross",
		"score": score,
		"ageMs": ageMs,
	})
}

// SendOwwWake asks the controller to start a voice turn, because on-device
// scoring crossed the wake threshold and owwOnDevice is "on".
//
// The difference from SendOwwShadowCross is only what the controller does with
// it, but the difference matters enough to be its own message type: a crossing
// is a measurement and may be dropped freely, while this one starts a turn and
// a receiver must be able to tell the two apart without consulting the config
// it thinks the device has. The threshold rides along because the controller
// records the bar a wake actually cleared, and during barge-in that is the
// lower one.
//
// ageMs is how long ago the crossing happened on the device's monotonic clock,
// for the same reason as shadow crossings: an Echo's wall clock is unreliable
// before NTP. The controller needs it to compare claims across devices without
// network delay deciding which room answers.
//
// Under private listening the wake also opened `session`, whose audio follows
// on the data plane as frameTypeListen, and carries the room's noise floor
// (the controller can no longer measure it from a stream it does not get) and
// whether the speaker was playing, which is what makes it a barge-in. Session
// 0 means no session: the device is streaming, and those fields are omitted.
//
// capturedMono is the same instant as ageMs on MonoMs's clock. ageMs is
// measured when the message is built, so time the message then spends in
// flight is invisible to it; capturedMono is not, once the controller has
// mapped the clock from ping replies.
//
// level is how loud the wake word was here (wakelevel.go), nil if its frames
// had already left the ring; the controller logs it with the capture time.
func (c *ControlClient) SendOwwWake(model string, score, threshold float32, capturedAt time.Time,
	session uint32, floor float64, barge bool, level *WakeLevel) {
	msg := map[string]interface{}{
		"type":         "oww_wake",
		"score":        score,
		"threshold":    threshold,
		"ageMs":        time.Since(capturedAt).Milliseconds(),
		"capturedMono": MonoMs(capturedAt),
	}
	// Which wake word fired (#112, capability wake_word_2): the model as the
	// config named it, so the controller sends HA that word's phrase.
	if model != "" {
		msg["model"] = model
	}
	if session != 0 {
		msg["session"] = session
		msg["floor"] = floor
		msg["barge"] = barge
	}
	if level != nil {
		msg["level"] = level.Level
		msg["peak"] = level.Peak
	}
	_ = c.writeJSON(msg)
}

// SendListenState reports what the device is actually doing with its wake
// stream — the "is it" to oww_local_only's "could it". Sent on every change
// and after every ack, since the controller keeps no memory of it across a
// reconnect.
// wakeClips says each wake also sends the audio before it (wakeclip.go), which
// the dashboard must show beside "listening privately".
func (c *ControlClient) SendListenState(state, reason string, wakeClips bool) error {
	msg := map[string]interface{}{"type": "listen_state", "state": state,
		"wakeClips": wakeClips}
	if reason != "" {
		msg["reason"] = reason
	}
	return c.writeJSON(msg)
}

// linkProbeWait is how long a suspect link has to answer a ping.
const linkProbeWait = 5 * time.Second

// probeLink asks a link that has just gone quiet to prove it is alive, and
// lets the read loop fail if it does not. Without it a link that dies with no
// close looks normal for up to wsPongWait: the Echo hears its wake word,
// gives up after 3 s and says nothing (D131). It asks first, since a
// controller that merely stalled is a healthy link. Any answer puts the
// ordinary deadline back.
func (c *ControlClient) probeLink() {
	c.connMu.Lock()
	conn := c.conn
	c.connMu.Unlock()
	if conn == nil {
		return
	}
	log.Printf("[control] wake not answered and nothing heard since — checking the link")
	conn.SetReadDeadline(time.Now().Add(linkProbeWait))
	_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(linkProbeWait))
}

// SendListenEnd reports a session the device closed without being told to.
func (c *ControlClient) SendListenEnd(session uint32, reason string) {
	if reason == string(listen.ReasonAckTimeout) &&
		time.Since(time.Unix(0, c.lastRx.Load())) >= listen.DefaultAckTimeout {
		c.probeLink()
	}
	_ = c.writeJSON(map[string]interface{}{
		"type":    "listen_end",
		"session": session,
		"reason":  reason,
	})
}

// setFeatures records the controller's capability list from the ack,
// replacing any set from a previous connection — a reconnect can land on a
// different controller, or the same one after an upgrade.
func (c *ControlClient) setFeatures(features []string) {
	m := make(map[string]bool, len(features))
	for _, f := range features {
		m[f] = true
	}
	c.featureMu.Lock()
	c.features = m
	c.featureMu.Unlock()
}

// HasFeature reports whether the controller announced a capability on the
// ack. False for every feature on an older controller, which is the correct
// reading: it cannot do the thing, so keep doing what already worked.
func (c *ControlClient) HasFeature(name string) bool {
	c.featureMu.Lock()
	defer c.featureMu.Unlock()
	return c.features[name]
}

// FeatureBleAdvertsData is announced by a controller that can read BLE
// advertisement batches off the DATA plane (frameTypeBleAdverts). Without
// it the device must keep using the control plane, because an old
// controller ignores unknown frame types and would drop every advert in
// silence.
const FeatureBleAdvertsData = "ble_adverts_data"

// FeatureBleConnect is announced by a controller that drives Bluetooth LE
// connections through this device (frameTypeBleGatt both ways). Without it
// nothing is sent: an older controller ignores the frame, and a result nobody
// reads is a connection held for nobody.
const FeatureBleConnect = "ble_connect"

// FeatureListenSession is announced by a controller that understands
// private-listening sessions: listen_state, session-tagged oww_wake, the
// frameTypeListen audio frame, and the listen_* replies. Without it the device
// keeps streaming, because an older controller only acts on a device wake when
// wake-stream frames are arriving — a device that went quiet on it would be
// deaf.
const FeatureListenSession = "listen_session"

// FeatureWakeClip is announced by a controller that stores wake clips
// (frameTypeWakeClip). Without it none are kept or sent.
const FeatureWakeClip = "wake_clip"

// FeatureOutputChain is announced by a controller that sends this device's
// audio UNPROCESSED and leaves EQ, bass guard and limiter to the device.
// Absent, the controller is still processing and the device must not.
const FeatureOutputChain = "output_chain"

// FeatureOpusTurns is announced by a controller that can decode turn audio
// sent as Opus (frameTypeOpus). Absent, turns go up as raw PCM.
const FeatureOpusTurns = "opus_turns"

// SendBleAdverts forwards a batch of BLE advertisements to the controller
// (bluetooth_proxy path). adverts is marshalled as-is — []bluetooth.Advert,
// whose Data field JSON-encodes as base64. Safe for concurrent use —
// silently drops if not connected (adverts are ephemeral by nature).
func (c *ControlClient) SendBleAdverts(adverts interface{}) {
	_ = c.writeJSON(map[string]interface{}{
		"type":    "ble_adverts",
		"adverts": adverts,
	})
}

// SendWifiScanResult reports scan results (or a scan error) upstream.
// networks is marshalled as-is; pass nil with errMsg on failure.
func (c *ControlClient) SendWifiScanResult(networks interface{}, errMsg string) {
	_ = c.writeJSON(map[string]interface{}{
		"type":     "wifi_scan_result",
		"networks": networks,
		"error":    errMsg,
	})
}

func (c *ControlClient) writeJSON(v interface{}) error {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if c.conn == nil {
		return nil
	}
	c.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	return c.conn.WriteJSON(v)
}

func (c *ControlClient) lastKnownServer() *discovery.ServerInfo {
	c.serverAddrMu.RLock()
	defer c.serverAddrMu.RUnlock()
	return c.lastServer
}

// probeTCP reports whether addr (host:port) accepts a TCP connection
// within timeout.
func probeTCP(addr string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// idmePath is Amazon's ID Manager, exported by their kernel driver. It holds
// this unit's factory identity — serial, board_id, MAC addresses, per-unit ALS
// and microphone calibration — and the files are world-readable.
//
// A variable so tests can point it elsewhere.
var idmePath = "/proc/idme/serial"

// GetSerialNo returns this unit's serial. The whole fleet is keyed on it, so a
// wrong or missing answer is not cosmetic: every device that cannot resolve one
// registers as "unknown-device" and they collide with each other.
//
// Three sources, in descending order of how much has to be working for them to
// answer:
//
//  1. /proc/idme/serial — the hardware value, straight from Amazon's kernel
//     driver. No property service, no bootloader argument, and it answers
//     identically under FireOS, emOS and TWRP. Verified 2026-09-15 on a v1
//     (FireOS 5, matching getprop exactly) and a v2 (FireOS 6, in recovery).
//  2. getprop ro.serialno — needs Android's property service, so FireOS only.
//  3. androidboot.serialno on the kernel command line, where the property came
//     from — needs Android's init NOT to have run, since it consumes every
//     androidboot.* argument and strips it from /proc/cmdline.
//
// idme leads because the cmdline is not reliably there to be read. On FireOS 6
// the kernel is 32-bit, COMMAND_LINE_SIZE is 1024, and emOS's own cmdline is
// 385 bytes against stock's 70 — which pushes androidboot.serialno, near the
// end of what LK appends, to byte 1040. It is truncated away before the kernel
// ever sees it, and both this and emOS's init then correctly find nothing.
// Measured on the spare, 2026-09-15.
func GetSerialNo() string {
	if serial := serialFromIdme(); serial != "" {
		return serial
	}
	out, err := exec.Command("getprop", "ro.serialno").Output()
	if err == nil {
		if serial := sanitiseSerial(string(out)); serial != "" {
			return serial
		}
	}
	// Last resort, and the only source that can be WRONG rather than absent.
	// The kernel truncates at COMMAND_LINE_SIZE wherever it lands, so a cut
	// mid-value leaves a short but well-formed serial — and it cannot be told
	// apart from a real one, because procfs appends a newline either way and a
	// serial legitimately last on the line looks identical. Hence the log line:
	// the fallback being used at all is the thing worth seeing, since every
	// device with an idme node should never reach here.
	if serial := serialFromCmdline(); serial != "" {
		log.Printf("[control] Serial came from the kernel cmdline, not idme — "+
			"%q may be truncated; check /proc/idme/serial", serial)
		return serial
	}
	log.Printf("[control] Warning: no serial from idme, getprop or cmdline: %v", err)
	return "unknown-device"
}

func serialFromIdme() string {
	// Not cached, for the reason als.resolve() documents: this is first asked
	// at registration, moments after boot, and a negative answer frozen there
	// would outlive the condition that caused it.
	b, err := os.ReadFile(idmePath)
	if err != nil {
		return ""
	}
	return sanitiseSerial(string(b))
}

// sanitiseSerial trims and validates a serial read from a device file.
//
// procfs hands back a value with no trailing newline, other sources add one,
// and a partially written or absent field can read as NULs. Anything that is
// not printable ASCII is rejected outright rather than passed on: a serial is
// an identifier the controller stores, logs and keys rows on, and a plausible
// but corrupt one is worse than none, since "unknown-device" at least says so.
func sanitiseSerial(raw string) string {
	if i := strings.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return ""
		}
	}
	return s
}

// A variable so tests can point it elsewhere, like idmePath.
var cmdlinePath = "/proc/cmdline"

func serialFromCmdline() string {
	b, err := os.ReadFile(cmdlinePath)
	if err != nil {
		return ""
	}
	const key = "androidboot.serialno="
	for _, field := range strings.Fields(string(b)) {
		if strings.HasPrefix(field, key) {
			return sanitiseSerial(strings.TrimPrefix(field, key))
		}
	}
	return ""
}

func getLocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	addr := conn.LocalAddr().(*net.UDPAddr)
	ip := addr.IP.String()
	if idx := strings.IndexByte(ip, '%'); idx >= 0 {
		ip = ip[:idx]
	}
	return ip
}
