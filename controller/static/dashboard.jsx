const { useState, useEffect, useRef, useCallback, useMemo } = React;

// The bundle THIS page is executing, read off its own script tag.
//
// _serve_dashboard stamps `?v=<mtime>` onto the URL so a browser cannot serve
// a cached bundle after a deploy — but that only bites on a page LOAD. A tab
// left open across a controller update keeps its JavaScript indefinitely, and
// until this existed nothing in the page could tell.
//
// It is not a cosmetic problem. On 2026-09-10 a provisioning run on a stale
// tab silently skipped a step that had shipped hours earlier: the server was
// right, the file on disk was right, and the wizard was running yesterday's
// code. The version in the header made it WORSE — that comes from the API, so
// it names the new controller while the old code runs, which is the one number
// somebody checks to rule this out.
//
// "" when the tag cannot be found, which compares equal to the "" the server
// sends for an unreadable bundle: the check then says nothing rather than
// prompting for a reload that would fix nothing.
const LOADED_BUNDLE = (() => {
  try {
    const el = document.querySelector('script[src*="dashboard.js"]');
    return new URL(el.src, location.href).searchParams.get('v') || '';
  } catch { return ''; }
})();

// ─── Ingress ──────────────────────────────────────────────────────────────────

// Under Home Assistant Ingress the dashboard is mounted below a generated
// path (e.g. /api/hassio_ingress/<token>/), not at the site root — the
// server injects a matching <base href> (see em_api.py's
// _with_ingress_base). Every absolute "/api/..." path in this file has to
// become relative through this so it resolves under that base instead of
// bypassing it straight to the root. A no-op outside ingress, where the
// page's own URL already is the root.
function ingressPath(path) {
  return path.startsWith('/') ? `.${path}` : path;
}

// True when the page is being served through Home Assistant's ingress
// gateway. Read off the injected <base href> rather than /api/system/status's
// ha_ingress, so it is available synchronously and to code with no API token
// — the WebUSB check runs before any of that.
function isIngress() {
  return document.baseURI.includes('/hassio_ingress/');
}

// Why WebUSB is unavailable, or null when it is fine.
//
// The emOS console's USB identity: emos/init/init.c sets idVendor 1949 and
// idProduct 2007 on every board. Filtering Web Serial's picker on it leaves
// the Echo alone instead of every port the computer has (32 ttyS entries on
// a typical x86 Linux box, #1346). `showAll` is the way out if a browser or
// OS reports the IDs differently and the filtered picker comes up empty.
const EMOS_CONSOLE_USB = { usbVendorId: 0x1949, usbProductId: 0x2007 };

function serialPickerOptions(showAll) {
  return showAll ? {} : { filters: [EMOS_CONSOLE_USB] };
}

// WebUSB will not claim an interface another program holds; webadb turns
// Chrome's NetworkError into "already in used by another program". After an
// unlock that program is nearly always the adb server, which keeps running
// (#1346). null for any other failure, which keeps its own message.
function usbClaimHint(e) {
  const msg = String((e && e.message) || e || '');
  const cause = e && e.cause;
  if (/already in used? by another program|unable to claim/i.test(msg)
      || (e && e.name === 'NetworkError') || (cause && cause.name === 'NetworkError')) {
    return 'Another program holds the Echo\u2019s USB connection, usually an adb server '
      + 'left running from the unlock. Run `adb kill-server` on this computer and connect again.';
  }
  return null;
}

// WebUSB needs a secure context and no amount of code changes that, so this
// exists only to say so BEFORE somebody unboxes a device — it used to surface
// at the first click of Connect, with a cable already in their hand.
//
// One copy, read by both the wizard's pre-flight panel and requestDevice's
// throw. A second copy would drift, and this is text somebody acts on.
//
// The origin is named because Chrome's allowlist matches scheme, host and port
// exactly, and the add-on's page is served from HOME ASSISTANT's origin rather
// than the controller's — so an entry added for the standalone dashboard does
// nothing here and gives no clue why (#169).
function webUsbBlocked() {
  if (navigator.usb) return null;
  const origin = window.location.origin;
  // A secure page with no WebUSB is the BROWSER: Firefox and Safari do not
  // implement it. Telling that person their HTTPS address is not secure sent
  // them to fix a certificate that was fine (#844).
  if (window.isSecureContext === true) {
    return {
      origin,
      why: 'USB is not available in this browser.',
      fix: 'Open this page in Chrome or Edge on a computer: Firefox and Safari have no WebUSB.',
    };
  }
  return {
    origin,
    why: `USB is blocked: ${origin} is not a secure address.`,
    // Under the add-on there is no localhost route to offer:
    // _ingress_only_middleware rejects anything that is not the Supervisor
    // gateway, so suggesting a direct port would send the user to a 403.
    fix: isIngress()
      ? `Serve Home Assistant over HTTPS, or allow ${origin} at `
        + `chrome://flags/#unsafely-treat-insecure-origin-as-secure and relaunch `
        + `the browser. The controller's own address does not cover this one.`
      : `Use http://localhost:8768 on this computer, or allow ${origin} at `
        + `chrome://flags/#unsafely-treat-insecure-origin-as-secure and relaunch `
        + `the browser.`,
  };
}

function ingressWebSocketUrl(path) {
  const url = new URL(ingressPath(path), document.baseURI);
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  return url.toString();
}

// ─── API ──────────────────────────────────────────────────────────────────────

const API = {
  token: null,
  role: null,

  // Set by App to its logout handler. Every 401 below routes through
  // `unauthorized()` rather than only the call sites that remember to check,
  // because the ones that forget do not fail visibly — they retry.
  //
  // A left-open tab did exactly that on the EA controller (#359): the 5s poll
  // caught its own 401 and discarded it, so an expired session produced 1262
  // consecutive 401s over 13 hours, every 5 seconds, with nothing on screen
  // saying the session had died. It also cost 21% of the controller's log
  // ring, which is the half that hurts someone else — a support bundle
  // collected in that state reaches back hours less far.
  onUnauthorized: null,
  _unauthFired: false,

  // Guarded, because every in-flight request 401s at once and the logout
  // handler's own POST /api/auth/logout would re-enter this.
  unauthorized() {
    if (this._unauthFired) return;
    this._unauthFired = true;
    if (this.onUnauthorized) this.onUnauthorized();
  },

  headers() {
    const h = { 'Content-Type': 'application/json' };
    if (this.token) h['Authorization'] = `Bearer ${this.token}`;
    return h;
  },

  async get(path) {
    const r = await fetch(ingressPath(path), { headers: this.headers() });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    const data = await r.json();
    if (!r.ok) throw data;
    return data;
  },

  async post(path, body) {
    const r = await fetch(ingressPath(path), { method: 'POST', headers: this.headers(), body: JSON.stringify(body) });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    const data = await r.json();
    if (!r.ok) throw data;
    return data;
  },

  async patch(path, body) {
    const r = await fetch(ingressPath(path), { method: 'PATCH', headers: this.headers(), body: JSON.stringify(body) });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    const data = await r.json();
    if (!r.ok) throw data;
    return data;
  },

  async del(path) {
    const r = await fetch(ingressPath(path), { method: 'DELETE', headers: this.headers() });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    const data = await r.json();
    if (!r.ok) throw data;
    return data;
  },

  // Binary GET. Sessions are Bearer-header-only (no cookie is ever set), so
  // anything the browser fetches for itself — an <a download>, an <audio
  // src> — would 401. Everything binary comes through here and is handed on
  // as an object URL, which also keeps the token out of the URL bar.
  async blob(path) {
    const h = {};
    if (this.token) h['Authorization'] = `Bearer ${this.token}`;
    const r = await fetch(ingressPath(path), { headers: h });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    if (!r.ok) {
      let data = { code: 'error', status: r.status };
      try { data = await r.json(); } catch {}
      throw data;
    }
    return r.blob();
  },

  async upload(path, file, fieldName = 'binary') {
    const h = {};
    if (this.token) h['Authorization'] = `Bearer ${this.token}`;
    const form = new FormData();
    form.append(fieldName, file);
    const r = await fetch(ingressPath(path), { method: 'POST', headers: h, body: form });
    if (r.status === 401) { API.unauthorized(); throw { code: 'not_authenticated', status: 401 }; }
    const data = await r.json();
    if (!r.ok) throw data;
    return data;
  },
};

// ─── Helpers ──────────────────────────────────────────────────────────────────

// owwModel display label: stock names ("hey_jarvis_v0.1") and custom model
// file paths ("/app/data/oww_models/hey_clara.onnx") both prettify, in the
// Config picker's casing ("Hey Jarvis", "Hey Clara").
function wwModelLabel(v) {
  if (!v) return '—';
  if (v.endsWith('.onnx')) v = v.split('/').pop().replace(/\.onnx$/, '');
  return v.replace(/_v[\d.]+$/, '').replace(/_/g, ' ')
    .replace(/\b[a-z]/g, c => c.toUpperCase());
}

// The two wake word slots (#112) as one decision: the keys to write when a
// tile is asked to take slot 1 or 2, or null when it cannot. A word already in
// the other slot swaps with it (each slot's sensitivity moves with its word);
// asking slot 2 for its own word clears it; a word that says the same phrase
// as the other slot is refused, as the controller refuses the pair
// (em_device_config.validate_wake_words). Word 1 is never left empty.
function wakePhrase(v) { return wwModelLabel(v).toLowerCase(); }
function assignWakeSlot(config, value, slot) {
  const one = config.owwModel || '', two = config.owwModel2 || '';
  const swap = { owwModel: two, owwModel2: one,
                 owwThreshold: config.owwThreshold2 ?? 0.5, owwThreshold2: config.owwThreshold ?? 0.5 };
  if (slot === 1) {
    if (value === one) return {};
    if (value === two) return swap;
    if (two && wakePhrase(value) === wakePhrase(two)) return null;
    return { owwModel: value };
  }
  if (value === two) return { owwModel2: '' };
  if (value === one) return two ? swap : null;
  if (wakePhrase(value) === wakePhrase(one)) return null;
  return { owwModel2: value };
}

// The wake bar an Echo is sent: em_wake_bar.effective, mirrored. A stored
// owwThreshold other than the seed 0.5 is someone's choice and wins; else the
// model's recommended_threshold (forge metadata, from /api/oww_models); else 0.5.
// word 1 is the second wake word (#112): owwThreshold2 against owwModel2.
const WAKE_SEED = 0.5, WAKE_BAR_MAX = 0.975;
function wakeBar(cfg, models, word = 0) {
  const [tk, mk] = word ? ['owwThreshold2', 'owwModel2'] : ['owwThreshold', 'owwModel'];
  const stored = typeof cfg?.[tk] === 'number' ? cfg[tk] : WAKE_SEED;
  const m = (models || []).find(x => x.path === cfg?.[mk]);
  const rec = typeof m?.recommended_threshold === 'number'
    ? Math.min(m.recommended_threshold, WAKE_BAR_MAX) : null;
  if (stored !== WAKE_SEED) return { value: stored, source: 'set', rec };
  if (rec != null) return { value: rec, source: 'model', rec };
  return { value: stored, source: 'default', rec };
}

// Custom wake models in the controller's data volume, with each one's
// recommended bar. Admin-only endpoint: the list stays empty otherwise.
function useWakeModels() {
  const [models, setModels] = useState([]);
  const reload = useCallback(async () => {
    try { setModels((await API.get('/api/oww_models')).models || []); }
    catch (e) { /* endpoint requires auth; list just stays empty */ }
  }, []);
  useEffect(() => { reload(); }, [reload]);
  return [models, reload];
}

function uptime(s) {
  if (!s) return '—';
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

// A health level from the controller (ok / warn / error) as a row colour.
function _levelColor(level) {
  return level === 'error' ? 'var(--error)' : level === 'warn' ? 'var(--warn)'
       : level === 'ok' ? 'var(--ok)' : undefined;
}

function relTime(ts) {
  if (!ts) return '—';
  const d = Date.now() - ts * 1000;
  if (d < 60000) return `${Math.floor(d / 1000)}s ago`;
  if (d < 3600000) return `${Math.floor(d / 60000)}m ago`;
  if (d < 86400000) return `${Math.floor(d / 3600000)}h ago`;
  return `${Math.floor(d / 86400000)}d ago`;
}

// Controller-generated device log lines (`device_log` on the shared events
// socket) are the only progress channel a long shell-plane operation has —
// the POST that starts it does not return until it is finished. Components
// that need to watch them live subscribe here instead of having the whole
// stream drilled down through props.
const _logSubs = new Set();
function subscribeDeviceLog(fn) { _logSubs.add(fn); return () => _logSubs.delete(fn); }
function _emitDeviceLog(deviceId, entry) {
  _logSubs.forEach(fn => { try { fn(deviceId, entry); } catch (e) { console.error(e); } });
}

function deviceState(d) {
  if (!d.approved)  return { key: 'pending',   label: 'Pending',   color: 'var(--accent-hi)', dot: '#8ab0d0', lcd: 'var(--accent-lit)' };
  if (!d.connected) return { key: 'offline',   label: 'Offline',   color: 'var(--warn)', dot: '#d4703a', lcd: 'var(--lcd-offline)' };
  if (d.muted)      return { key: 'muted',     label: 'Muted',     color: 'var(--error)', dot: '#c04040', lcd: 'var(--lcd-muted)' };
  if (d.speaking)   return { key: 'speaking',  label: 'Speaking',  color: 'var(--accent)', dot: '#4080d0', lcd: 'var(--lcd-speaking)' };
  if (d.thinking)   return { key: 'thinking',  label: 'Thinking',  color: 'var(--warn)', dot: '#a08020', lcd: 'var(--lcd-thinking)' };
  if (d.listening)  return { key: 'listening', label: 'Listening', color: 'var(--ok)', dot: '#40906a', lcd: 'var(--lcd-listening)' };
  return               { key: 'idle',      label: 'Idle',      color: 'var(--muted)', dot: '#aaaaaa', lcd: 'var(--lcd-dim)' };
}

function eventAccent(level) {
  return { info: 'var(--ok)', warn: 'var(--warn)', error: 'var(--error)' }[level] || 'var(--muted)';
}

// ─── Components ───────────────────────────────────────────────────────────────

function Lcd({ label, value, color, size = 'var(--fs-xl)', maxChars }) {
  return (
    <div className="em-lcd">
      {label && <div className="em-lcd__label">{label}</div>}
      {/* The glow is mixed, not hex-concatenated. It used to be `${color}88`,
          which worked only while every colour was a literal — the moment the
          call sites became var(--lcd-green) it produced `var(--lcd-green)88`,
          invalid CSS that drops the whole declaration. The glow silently
          disappeared. color-mix takes a var(); 0x88 is 53%. */}
      <div style={{ fontFamily: "var(--font-mono)", fontSize: size, color: color || 'var(--lcd-green)', lineHeight: 1,
                    textShadow: `0 0 8px color-mix(in srgb, ${color || 'var(--lcd-green)'} 53%, transparent)`,
                    whiteSpace: 'nowrap' }}
           title={maxChars && typeof value === 'string' && value.length > maxChars ? value : undefined}>
        {maxChars && typeof value === 'string' ? _middleEllipsis(value, maxChars, 7) : value}
      </div>
    </div>
  );
}

function Pill({ children, accent, danger, disabled, onClick, small, big }) {
  // Variants as classes, not a ternary chain per property. :disabled is
  // handled in CSS, so it beats every variant without this having to know
  // the precedence.
  const cls = ['em-pill',
    small  && 'em-pill--small',
    big    && 'em-pill--big',
    accent && 'em-pill--accent',
    danger && 'em-pill--danger'].filter(Boolean).join(' ');
  return <button className={cls} onClick={onClick} disabled={disabled}>{children}</button>;
}

// ThemeToggle — light/dark, remembered per browser.
//
// The theme itself is applied by an inline script in dashboard.html so it is
// set before first paint; this only flips the attribute that script wrote and
// records the choice. Reading the attribute rather than holding the source of
// truth in React means the two can never disagree.
//
// Defaults to the OS preference until the user picks, and the pick then wins
// permanently — someone who chooses light at their desk does not want it
// flipping at sunset because their laptop does.
function ThemeToggle() {
  const [theme, setTheme] = useState(
    () => document.documentElement.getAttribute('data-theme') || 'light');

  function flip() {
    const next = theme === 'dark' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', next);
    try { localStorage.setItem('em-theme', next); } catch (e) { /* private mode */ }
    setTheme(next);
  }

  return (
    <IconButton onClick={flip}
      label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}>
      {theme === 'dark' ? '☾' : '☀'}
    </IconButton>
  );
}

// IconButton — the round icon control in the header. One shell so the theme
// toggle, settings and sign-out are the same object at three sizes of glyph
// rather than three near-identical buttons.
//
// `label` is required and does double duty: the tooltip and the accessible
// name. An icon-only control has no visible text, so without it the button is
// a mystery to a screen reader and a guess to everyone else.
function IconButton({ onClick, label, danger, accent, busy, disabled, children }) {
  const cls = ['em-iconbtn', accent && 'em-iconbtn--accent', busy && 'em-iconbtn--busy']
    .filter(Boolean).join(' ');
  return (
    <button className={cls} onClick={onClick} title={label} aria-label={label}
            aria-busy={busy || undefined} disabled={disabled || busy}
            style={danger ? { color: 'var(--error)' } : undefined}>
      {children}
    </button>
  );
}

// Check-for-updates: a refresh arc. Spins while the check is in flight, which
// is the only progress this action can show — it is a single request whose
// answer is "yes" or "no".
function RefreshIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true"
         stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
      <path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9"/>
      <path d="M13.7 2.4v3.2h-3.2"/>
    </svg>
  );
}

// Deploy-to-fleet: an arrow rising out of a tray. Up rather than down because
// this pushes firmware out to the devices; a download arrow would say the
// opposite of what the button does.
function DeployIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true"
         stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
      <path d="M8 10.5V2.5"/>
      <path d="M5 5.5 8 2.5l3 3"/>
      <path d="M2.5 10.5v2a1 1 0 0 0 1 1h9a1 1 0 0 0 1-1v-2"/>
    </svg>
  );
}

// Sign-out mark: a door with an arrow leaving it. Drawn rather than set in
// type because Unicode has no unambiguous glyph for it — the near misses are
// power (⏻), which reads as "shut the device down", and escape (⎋), which
// almost nobody recognises.
function SignOutIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true"
         stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round">
      <path d="M6 2.5H3.5A1.5 1.5 0 0 0 2 4v8a1.5 1.5 0 0 0 1.5 1.5H6"/>
      <path d="M10.5 11 14 8l-3.5-3"/>
      <path d="M14 8H6"/>
    </svg>
  );
}

// SectionLabel — the small uppercase mono heading used throughout. One
// definition instead of the same inline style repeated per call site.
function SectionLabel({ children, style }) {
  return (
    <div className="em-label" style={style}>
      {children}
    </div>
  );
}

// Panel — bordered card grouping related controls. Gives tab content a
// consistent visual structure instead of floating elements.
function Panel({ label, children, style }) {
  return (
    <div className="em-panel" style={style}>
      {label && <SectionLabel>{label}</SectionLabel>}
      {children}
    </div>
  );
}

// CircleButton — the round header button (close, delete). One treatment
// everywhere instead of per-modal variants.
function CircleButton({ onClick, title, color, children }) {
  return (
    <button onClick={onClick} title={title} style={{
      background: 'linear-gradient(180deg,var(--sunken),var(--border))', border: '1px solid var(--muted)',
      borderRadius: '50%', width: 28, height: 28, display: 'flex', alignItems: 'center',
      justifyContent: 'center', cursor: 'pointer', boxShadow: '0 1px 0 var(--sheen) inset',
      color: color || 'var(--text2)', fontSize: 'var(--fs-xl)', fontWeight: 300, lineHeight: 1,
    }}>{children}</button>
  );
}

function Slider({ label, sub, value, min, max, step = 1, unit = '', formatValue, onChange, disabled = false }) {
  const display = formatValue ? formatValue(value) : `${value}${unit}`;
  // minWidth: 0 (root + label div) and width: 100% on the range input for
  // the same reason as Toggle below: a grid item's min-width defaults to
  // its content, so a fixed-min-width native range input (~129px) plus the
  // label row forced narrow grid columns wider than their track — the
  // controls leaked past the panel edge on phone widths.
  return (
    <div className="em-field">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', marginBottom: 'var(--space-3)', minWidth: 0, gap: 'var(--space-4)' }}>
        <div style={{ minWidth: 0 }}>
          <span className={disabled ? 'em-field__label em-field__label--disabled' : 'em-field__label'}>{label}</span>
          {sub && <span className="em-field__aside">{sub}</span>}
        </div>
        <Lcd value={display} size="var(--fs-base)" />
      </div>
      {/* A control whose feature the device lacks is shown disabled WITH the
          reason (in sub), never as one that silently does nothing. */}
      <input type="range" min={min} max={max} step={step} value={value} disabled={disabled}
        aria-label={typeof label === 'string' ? label : undefined}
        style={{ width: '100%', opacity: disabled ? 0.45 : 1 }}
        onChange={e => onChange(Number(e.target.value))} />
    </div>
  );
}

// A plain number box, for settings where the exact value is the point.
//
// Slider is right for anything tuned by ear against a real room — the LED
// meter response, duck depth — where you drag and listen and the number is
// incidental. It is wrong when somebody already knows what they want, because
// `step` decides which values exist at all: the console timeout ran 0-90 at
// step 5, so "twenty minutes" meant hunting a 1px target and "seven" was not
// expressible.
//
// `disabled` is honoured in the HANDLER as well as the styling, for the reason
// spelled out on Toggle below: a control that greys itself while still writing
// is worse than one that does nothing, because the stored setting then
// disagrees with what is on screen.
//
// INTEGERS ONLY, and enforced by stripping non-digits as they are typed rather
// than by rounding afterwards. Rounding looks equivalent and is not: `0.1`
// rounds to 0, and 0 here means NEVER — so the one entry a person makes when
// they want the shortest possible timeout would silently turn the timeout off.
// Stripping makes 0 reachable only by typing it, which is the property worth
// having. It also matches the device, whose parser reads digits and stops at
// anything else (`console_timeout_secs` in emos/init/init.c), so a fraction
// would land there as 0 regardless — better refused at the box than
// reinterpreted three layers down.
//
// Empty input is allowed WHILE TYPING and simply not committed — clearing the
// box to type a new number must not write 0 mid-keystroke, for the same
// reason. The value is clamped on commit rather than rejected, so a typed 200
// becomes the maximum instead of an error nobody can act on.
function NumberField({ label, sub, value, min = 0, max = 100, unit = '',
                       onChange, disabled = false }) {
  const [text, setText] = useState(String(value ?? min));

  // Follow the stored value when it changes underneath us (a fleet config
  // load, or reverting a section), except while this box is being edited.
  const [editing, setEditing] = useState(false);
  useEffect(() => { if (!editing) setText(String(value ?? min)); }, [value, editing, min]);

  const digits = (s) => String(s).replace(/[^0-9]/g, '');

  const commit = (raw) => {
    if (disabled) return;
    if (raw === '') return;                       // still typing
    const n = Number(raw);
    if (!Number.isInteger(n)) return;
    onChange(Math.min(max, Math.max(min, n)));
  };

  return (
    <div className="em-field">
      <div style={{ marginBottom: 'var(--space-3)' }}>
        <span className={disabled ? 'em-field__label em-field__label--disabled' : 'em-field__label'}>{label}</span>
      </div>
      {sub && <div className="em-field__help">{sub}</div>}
      <div style={{ display: 'flex', gap: 'var(--space-4)', alignItems: 'center', minWidth: 0 }}>
        {/* text, not type="number": a number input still ACCEPTS "0.1" and
            "1e3" (and reports an empty string for them in some browsers,
            which is worse), so the filtering below would have nothing to bite
            on. inputMode brings up the numeric keypad regardless. */}
        <input type="text" inputMode="numeric" autoComplete="off"
          value={text} disabled={disabled}
          aria-label={typeof label === 'string' ? label : undefined}
          onFocus={() => setEditing(true)}
          onChange={e => { const d = digits(e.target.value); setText(d); commit(d); }}
          onBlur={e => {
            setEditing(false);
            // Snap the box back to what was actually stored, so a cleared or
            // out-of-range entry cannot be left on screen looking saved.
            const d = digits(e.target.value);
            const v = d === '' ? (value ?? min)
                               : Math.min(max, Math.max(min, Number(d)));
            setText(String(v));
            commit(String(v));
          }}
          className="em-inset em-input" style={{ width: 84, opacity: disabled ? 0.45 : 1 }}/>
        {unit && <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)' }}>{unit}</span>}
      </div>
    </div>
  );
}

function Toggle({ label, sub, value, onChange, disabled = false }) {
  // minWidth: 0 on the flex container and label lets long label/sub text
  // shrink and wrap instead of forcing the row (and the switch with it)
  // wider than the grid column — which pushed the switch past the edge of
  // the config dialog. flexShrink: 0 keeps the switch at full size.
  //
  // `disabled` is honoured in the HANDLER, not only in the styling — the
  // capability rule ("shown disabled with the reason, never a control that
  // silently does nothing") is a claim about what a click does, and a switch
  // that greys itself while still writing is worse than one that does
  // nothing: the stored setting then disagrees with what the control shows.
  // Slider has always taken the same prop; Toggle did not take it at all, so
  // every caller that wanted it had to fake it by neutering `value` and
  // `onChange` at the call site.
  return (
    <div className="em-field" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 'var(--space-5)' }}>
      <div style={{ minWidth: 0, flex: 1 }}>
        <span className={disabled ? 'em-field__label em-field__label--disabled' : 'em-field__label'}>{label}</span>
        {sub && <span className="em-field__aside">{sub}</span>}
      </div>
      {/* A switch to assistive tech and the keyboard, not only to a mouse:
          role, state, focus and Space/Enter. Also what release UAT finds it
          by (tools/uat). */}
      <div role="switch" aria-checked={!!value} aria-disabled={disabled || undefined}
        aria-label={typeof label === 'string' ? label : undefined}
        tabIndex={disabled ? -1 : 0}
        onClick={() => { if (!disabled) onChange(!value); }}
        onKeyDown={e => {
          if (disabled || (e.key !== ' ' && e.key !== 'Enter')) return;
          e.preventDefault();
          onChange(!value);
        }}
        style={{
        width: 36, height: 20, borderRadius: 10, cursor: disabled ? 'default' : 'pointer',
        position: 'relative', flexShrink: 0, opacity: disabled ? 0.45 : 1,
        background: value ? 'var(--accent)' : 'var(--muted)',
        border: value ? '1px solid var(--accent-deep)' : '1px solid var(--muted)',
        transition: 'background 0.15s',
      }}>
        <div style={{
          position: 'absolute', top: 2, left: value ? 17 : 2,
          width: 14, height: 14, borderRadius: 7,
          background: value ? 'var(--accent-tint)' : 'var(--bg)',
          transition: 'left 0.15s',
        }}/>
      </div>
    </div>
  );
}

// A write-only secret. The stored value is never sent to the browser — the
// controller hashes before storage and returns a sentinel — so there is
// nothing to display and the field cannot be a normal text input showing its
// own value.
//
// Three states, and the third is the one that gets forgotten: not set, set
// (unchanged), and being replaced. `isSet` says which of the first two we are
// in; typing moves to the third. Clearing sends the empty string, which is how
// a password is REMOVED — the same value the field has when none was ever set,
// which is why removal is an explicit button rather than "clear the box and
// save", where an accidental clear would silently unlock every device.
function PasswordField({ label, sub, isSet, onChange, disabled = false }) {
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState('');

  const stop = () => { setEditing(false); setText(''); };

  return (
    <div className="em-field">
      <div style={{ marginBottom: 'var(--space-3)' }}>
        <span className={disabled ? 'em-field__label em-field__label--disabled' : 'em-field__label'}>{label}</span>
        <span className="em-field__aside">
          {disabled ? '' : (isSet ? 'set' : 'not set')}
        </span>
      </div>
      {sub && <div className="em-field__help">{sub}</div>}
      {!disabled && (editing ? (
        <div style={{ display: 'flex', gap: 'var(--space-4)', alignItems: 'center', flexWrap: 'wrap' }}>
          <input type="password" autoFocus value={text} placeholder="new password"
            onChange={e => { setText(e.target.value); onChange(e.target.value); }}
            className="em-inset em-input" style={{ flex: '1 1 180px' }}/>
          <Pill small onClick={() => { onChange('__unchanged__'); stop(); }}>Cancel</Pill>
        </div>
      ) : (
        <div style={{ display: 'flex', gap: 'var(--space-4)', flexWrap: 'wrap' }}>
          <Pill small onClick={() => { setEditing(true); setText(''); onChange(''); }}>
            {isSet ? 'Change' : 'Set password'}
          </Pill>
          {isSet && <Pill small danger onClick={() => onChange('')}>Remove</Pill>}
        </div>
      ))}
    </div>
  );
}

// The controller address list (controllerEndpoints): addresses an Echo dials
// in order before falling back to mDNS. Fleet-only, so the per-device view
// shows it read-only. Ports keep digits only as typed, NumberField's rule; an
// empty port is sent as absent and the controller fills in its own.
function ControllerEndpointsField({ value, onChange, readOnly = false }) {
  const [link, setLink] = useState(null);
  useEffect(() => {
    if (readOnly) return;
    API.get('/api/system/status').then(s => setLink(s.link || null)).catch(() => {});
  }, [readOnly]);
  const rows = Array.isArray(value) ? value : [];
  const mono = "var(--font-mono)";
  const put = (i, k, v) => onChange(rows.map((r, j) => j === i ? { ...r, [k]: v } : r));
  const digits = v => { const d = String(v).replace(/\D/g, '').slice(0, 5); return d === '' ? '' : Number(d); };
  const add = () => onChange([...rows, {
    host: rows.length === 0 && link ? link.ip : '',
    port: link ? link.port : 8767,
    tlsPort: link ? link.tls_port : 8770,
  }]);
  return (
    <div className="em-field">
      <div className={readOnly ? 'em-field__label em-field__label--disabled' : 'em-field__label'} style={{ marginBottom: 'var(--space-3)' }}>
        Controller address
      </div>
      <div className="em-field__help">
        {readOnly
          ? 'set for the whole fleet on the fleet Config tab'
          : 'for Echos that cannot find this controller by mDNS — a VLAN or a tunnel. Tried in order, then mDNS. Written to connected Echos on save, the rest when they reconnect; used from the next reconnect. Needs firmware v2.16.0 or later.'}
      </div>
      {rows.length === 0 && (
        <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginBottom: 'var(--space-4)' }}>none — mDNS only</div>
      )}
      {rows.map((r, i) => (
        <div key={i} style={{ display: 'flex', gap: 'var(--space-4)', alignItems: 'center', flexWrap: 'wrap', marginBottom: 'var(--space-3)' }}>
          <input type="text" autoComplete="off" spellCheck="false" placeholder="IP or hostname"
            value={r.host ?? ''} disabled={readOnly} className="em-inset em-input"
            onChange={e => put(i, 'host', e.target.value)}
            style={{ flex: '3 1 160px' }}/>
          <input type="text" inputMode="numeric" placeholder="port" title="port"
            value={r.port ?? ''} disabled={readOnly} className="em-inset em-input"
            onChange={e => put(i, 'port', digits(e.target.value))}
            style={{ flex: '1 1 60px' }}/>
          <input type="text" inputMode="numeric" placeholder="TLS port" title="TLS port (0 = plain)"
            value={r.tlsPort ?? ''} disabled={readOnly} className="em-inset em-input"
            onChange={e => put(i, 'tlsPort', digits(e.target.value))}
            style={{ flex: '1 1 60px' }}/>
          {!readOnly && <Pill small danger onClick={() => onChange(rows.filter((_, j) => j !== i))}>Remove</Pill>}
        </div>
      ))}
      {!readOnly && rows.length < 8 && <Pill small onClick={add}>Add address</Pill>}
    </div>
  );
}

// A segmented choice, for settings with more than two states. Written as
// buttons rather than a native <select> so the unavailable options stay
// VISIBLE and disabled: the capability rule is that a device lacking a feature
// shows the control with the reason, and a native select would hide the option
// entirely, which reads as the feature not existing at all.
function Select({ label, sub, value, options, onChange, disabled = false }) {
  return (
    <div className="em-field">
      <div style={{ marginBottom: 'var(--space-3)', minWidth: 0 }}>
        <span className="em-field__label">{label}</span>
      </div>
      <div role="radiogroup" aria-label={typeof label === 'string' ? label : undefined}
        style={{ display: 'flex', gap: 'var(--space-3)', minWidth: 0 }}>
        {options.map(o => (
          <button
            key={o.value}
            role="radio" aria-checked={o.value === value}
            className={'em-pill em-pill--small' + (o.value === value ? ' em-pill--accent' : '')}
            disabled={disabled || !!o.disabled}
            style={{ flex: 1, minWidth: 0 }}
            onClick={() => { if (!(disabled || o.disabled)) onChange(o.value); }}>
            {o.label}
          </button>
        ))}
      </div>
      {sub && (
        <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginTop: 'var(--space-4)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}

// ─── EQ frequency response curve ─────────────────────────────────────────────

// The x axis gives each band an equal column, so every band's centre sits
// directly above its fader in EqSliders (both span the same width with eight
// equal columns). Between centres it is logarithmic; past the ends it carries
// on at the outer pair's spacing. fs is the device's chain rate: drawn at
// 22050 the 8k shelf bent the top of the curve the device never produces.
const EQ_FREQS = [125, 250, 500, 1000, 2000, 3500, 5500, 8000];

function eqFreqAt(u) {
  const F = EQ_FREQS, n = F.length, s = u * n - 0.5;
  if (s < 0) return F[0] * Math.pow(F[1] / F[0], s);
  if (s >= n - 1) return F[n-1] * Math.pow(F[n-1] / F[n-2], s - (n - 1));
  const i = Math.floor(s);
  return F[i] * Math.pow(F[i+1] / F[i], s - i);
}

function EqCurve({ bands, fs = 48000 }) {
  const Q = 1.4, DB_RANGE = 14, N = 160;
  const W = 400, H = 120, PT = 8, PB = 8;
  const IH = H - PT - PB;

  function peakCoeffs(fc, g) {
    const A = Math.pow(10, g/40), w0 = 2*Math.PI*fc/fs;
    const cw = Math.cos(w0), alpha = Math.sin(w0)/(2*Q), a0 = 1+alpha/A;
    return { b:[(1+alpha*A)/a0,(-2*cw)/a0,(1-alpha*A)/a0], a:[1,(-2*cw)/a0,(1-alpha/A)/a0] };
  }
  function loShelfCoeffs(fc, g) {
    const A = Math.pow(10, g/40), w0 = 2*Math.PI*fc/fs;
    const cw = Math.cos(w0), sw = Math.sin(w0), sqA = Math.sqrt(A), al = sw/Math.SQRT2;
    const a0 = (A+1)+(A-1)*cw+2*sqA*al;
    return { b:[A*((A+1)-(A-1)*cw+2*sqA*al)/a0, 2*A*((A-1)-(A+1)*cw)/a0, A*((A+1)-(A-1)*cw-2*sqA*al)/a0],
             a:[1, -2*((A-1)+(A+1)*cw)/a0, ((A+1)+(A-1)*cw-2*sqA*al)/a0] };
  }
  function hiShelfCoeffs(fc, g) {
    const A = Math.pow(10, g/40), w0 = 2*Math.PI*fc/fs;
    const cw = Math.cos(w0), sw = Math.sin(w0), sqA = Math.sqrt(A), al = sw/Math.SQRT2;
    const a0 = (A+1)-(A-1)*cw+2*sqA*al;
    return { b:[A*((A+1)+(A-1)*cw+2*sqA*al)/a0, -2*A*((A-1)+(A+1)*cw)/a0, A*((A+1)+(A-1)*cw-2*sqA*al)/a0],
             a:[1, 2*((A-1)-(A+1)*cw)/a0, ((A+1)-(A-1)*cw-2*sqA*al)/a0] };
  }
  function biquadMag({b, a}, f) {
    const w = 2*Math.PI*f/fs, c1=Math.cos(w), s1=Math.sin(w), c2=Math.cos(2*w), s2=Math.sin(2*w);
    const nR=b[0]+b[1]*c1+b[2]*c2, nI=-(b[1]*s1+b[2]*s2);
    const dR=1+a[1]*c1+a[2]*c2,    dI=-(a[1]*s1+a[2]*s2);
    return Math.sqrt((nR*nR+nI*nI)/(dR*dR+dI*dI));
  }
  const n = EQ_FREQS.length;
  const filters = bands.map((g, i) =>
    i === 0 ? loShelfCoeffs(EQ_FREQS[i], g) : i === n-1 ? hiShelfCoeffs(EQ_FREQS[i], g) : peakCoeffs(EQ_FREQS[i], g));
  const dbAt = f => 20*Math.log10(Math.max(filters.reduce((m, c) => m * biquadMag(c, f), 1), 1e-10));

  const xOf = u  => W * u;
  const yOf = db => PT + IH*(1 - (Math.max(-DB_RANGE, Math.min(DB_RANGE, db))+DB_RANGE)/(2*DB_RANGE));

  const us = Array.from({length: N}, (_, i) => i / (N - 1));
  const line = us.map((u, i) => `${i===0?'M':'L'}${xOf(u).toFixed(1)},${yOf(dbAt(eqFreqAt(u))).toFixed(1)}`).join(' ');
  const fill = `${line} L${W},${yOf(0).toFixed(1)} L0,${yOf(0).toFixed(1)}Z`;
  const centres = EQ_FREQS.map((f, i) => ({ x: xOf((i + 0.5) / n), y: yOf(dbAt(f)), on: bands[i] !== 0 }));

  const mono = { fontFamily: "var(--font-mono)", fontSize: 8, fill: 'var(--muted)' };
  return (
    <svg viewBox={`0 0 ${W} ${H}`} style={{ width:'100%', display:'block', marginBottom:'var(--space-3)', borderRadius:'var(--radius-sm)', overflow:'hidden' }}>
      <rect x={0} y={0} width={W} height={H} fill="var(--hairline)"/>
      {[-12, -6, 6, 12].map(db => (
        <line key={db} x1={0} x2={W} y1={yOf(db)} y2={yOf(db)}
          stroke="var(--muted)" strokeOpacity={0.25} strokeWidth={0.5} strokeDasharray="2,3"/>
      ))}
      {centres.map(({x}, i) => (
        <line key={i} x1={x} x2={x} y1={PT} y2={H-PB} stroke="var(--muted)" strokeOpacity={0.15} strokeWidth={0.5}/>
      ))}
      <line x1={0} x2={W} y1={yOf(0)} y2={yOf(0)} stroke="var(--muted)" strokeOpacity={0.5} strokeWidth={0.75}/>
      <path d={fill} fill="color-mix(in srgb, var(--accent) 18%, transparent)"/>
      <path d={line} fill="none" stroke="var(--accent)" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round"/>
      {centres.map(({x, y, on}, i) => (
        <circle key={i} cx={x} cy={y} r={3} fill={on ? 'var(--accent)' : 'var(--hairline)'}
          stroke="var(--accent)" strokeWidth={1.25}/>
      ))}
      {[-12, -6, 6, 12].map(db => (
        <text key={db} x={3} y={yOf(db) + 3} style={mono}>{db > 0 ? '+' : ''}{db}</text>
      ))}
    </svg>
  );
}

// ─── WiFi signal bars ─────────────────────────────────────────────────────────

// 2.4 or 5GHz from the frequency the device reports, or null when it has not
// reported one (old firmware, or wpa_cli unavailable when the stat was taken).
// Null rather than a guess: "2.4GHz" shown for a device we cannot actually
// see the band of is worse than showing nothing, since the whole point is
// spotting a device that has quietly landed on the slower radio.
function wifiBand(freqMhz) {
  if (!freqMhz) return null;
  return freqMhz >= 4900 ? '5GHz' : '2.4GHz';
}

function SignalBars({ rssi }) {
  // 0 bars = no signal / null, 4 bars = excellent
  const level = rssi == null ? 0
              : rssi > -60   ? 4
              : rssi > -70   ? 3
              : rssi > -80   ? 2
              : rssi > -90   ? 1
              :                0;
  const on  = level > 0 ? 'var(--ok)' : 'var(--track)';
  const off = 'var(--track)';
  const bars = [{h:4,y:11},{h:7,y:8},{h:10,y:5},{h:14,y:1}];
  return (
    <svg width={20} height={16} style={{ display:'block', flexShrink:0 }}>
      {bars.map((b,i) => (
        <rect key={i} x={i*5} y={b.y} width={4} height={b.h} rx={1}
          fill={i < level ? (level===1?'var(--error)':level===2?'var(--warn)':'var(--ok)') : off}/>
      ))}
    </svg>
  );
}

// Severity palette, shared with StatBar and SignalBars. The panel previously
// carried two: these desaturated tones and a brighter set (var(--error) and
// friends) that had crept in on the latency row, which is why the scalar
// metrics read as bolted on rather than designed.
const SEV = { ok: 'var(--ok)', warn: 'var(--warn)', bad: 'var(--error)', none: 'transparent' };

// MicroMeter is a 2px severity bar. It exists so the scalar metrics
// (link/latency/temp) share a visual grammar with the capacity bars above
// them, instead of being three bare numbers stacked at the end of the panel.
function MicroMeter({ pct, sev }) {
  return (
    <div style={{ height:2, borderRadius:1, background:'var(--track)', overflow:'hidden', marginTop:'var(--space-2)' }}>
      {pct != null && <div style={{ height:'100%', width:`${Math.max(2, Math.min(100, pct))}%`,
        background:SEV[sev] ?? SEV.ok, borderRadius:1, transition:'width 0.6s' }}/>}
    </div>
  );
}

// StatTile is one cell of the scalar row: label, value, optional glyph, and a
// headroom meter. `note` carries an exception worth seeing (thermal
// throttling), which is the only thing here that should ever shout.
//
// `sub` is the quiet counterpart: context that qualifies the value without
// being a problem, like which WiFi band a link reading was taken on. It is
// deliberately a separate prop rather than a second use of `note`, because
// `note` is red — routing neutral information through it would make every
// device look like it was in trouble.
const LINK_VERDICT = { good: 'Good', fair: 'Fair', poor: 'Poor' };

// One block per minute for the last 30, coloured by that minute's packet loss
// on the same thresholds as the Link verdict (em_tcp: good < 1%, poor >= 5%).
// Grey is a minute with no measurement — offline, or not yet reported — which
// must not read as a clean one. Newest on the right; hover for the figure.
function LinkStrip({ minutes }) {
  const n = minutes.length;
  const now = Math.floor(Date.now() / 60000);
  const hhmm = m => new Date(m * 60000).toLocaleTimeString([], { hour:'2-digit', minute:'2-digit' });
  return (
    <div style={{ marginTop:'var(--space-5)' }}>
      <div style={{ display:'flex', justifyContent:'space-between', fontFamily:"var(--font-mono)",
                    fontSize:'var(--fs-xs)', color:'var(--muted)', textTransform:'uppercase', letterSpacing:'var(--tracking-label)' }}>
        <span>Link quality · last {n} min</span><span>now</span>
      </div>
      <div style={{ display:'flex', gap:'var(--space-1)', marginTop:'var(--space-2)', height:10 }}>
        {minutes.map((p, i) => {
          const sev = p == null ? null : p >= 5 ? 'bad' : p >= 1 ? 'warn' : 'ok';
          const at = hhmm(now - (n - 1 - i));
          return (
            <div key={i} title={p == null ? `${at} · no data` : `${at} · ${p}% loss`}
                 style={{ flex:'1 1 0', borderRadius:1,
                          background: sev ? SEV[sev] : 'var(--track)' }}/>
          );
        })}
      </div>
    </div>
  );
}

// Read by a screen reader, not drawn: for a meaning otherwise carried only by
// colour (WCAG 1.4.1).
const SR_ONLY = { position:'absolute', width:1, height:1, overflow:'hidden',
                  clip:'rect(0 0 0 0)', whiteSpace:'nowrap' };

function StatTile({ label, value, unit, sev = 'ok', pct, glyph, note, sub, grade }) {
  const dim = value == null;
  return (
    <div style={{ flex:'1 1 0', minWidth:0 }} title={grade ? `${label}: ${grade}` : undefined}>
      <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                    textTransform:'uppercase', letterSpacing:'var(--tracking-label)', whiteSpace:'nowrap' }}>{label}</div>
      {/* FIXED height, and the glyph is centre-aligned rather than
          baseline-aligned.

          A flex item with no text baseline of its own — Link's SignalBars is
          a 16px SVG — has its BOTTOM EDGE aligned to the row's baseline, so
          it sits taller than the text and grew the whole row. That pushed the
          Link tile's meter several pixels below Latency's and Temp's, whose
          glyphs are ordinary text. Pinning the height decouples the meters'
          vertical position from whatever a tile puts in this row, so the row
          of meters lines up by construction rather than by coincidence. */}
      <div style={{ display:'flex', alignItems:'baseline', gap:'var(--space-2)', marginTop:'var(--space-2)', height:18 }}>
        <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-base)',
                       color: dim ? 'var(--muted)' : SEV[sev] ?? 'var(--text2)' }}>
          {dim ? '—' : value}
        </span>
        {!dim && unit && <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)' }}>{unit}</span>}
        {grade && <span style={SR_ONLY}>, {grade}</span>}
        {glyph && <span style={{ marginLeft:'auto', display:'flex', alignItems:'center',
                                 alignSelf:'center', flexShrink:0 }}>{glyph}</span>}
      </div>
      <MicroMeter pct={dim ? null : pct} sev={sev}/>
      {note && <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:SEV.bad, marginTop:'var(--space-1)' }}>{note}</div>}
      {!note && sub && <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', marginTop:'var(--space-1)' }}>{sub}</div>}
    </div>
  );
}

function StatBar({ label, pct, text }) {
  const color = pct == null ? 'transparent'
              : pct > 85   ? 'var(--error)'
              : pct > 65   ? 'var(--warn)'
              :               'var(--ok)';
  return (
    <div style={{ marginBottom: 'var(--space-6)' }}>
      <div style={{ display:'flex', justifyContent:'space-between', marginBottom:'var(--space-3)' }}>
        <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', textTransform:'uppercase', letterSpacing:'var(--tracking-label)' }}>{label}</span>
        <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--text2)' }}>{text ?? '—'}</span>
      </div>
      <div style={{ height:3, borderRadius:'var(--radius-xs)', background:'var(--track)', overflow:'hidden' }}>
        {pct != null && <div style={{ height:'100%', width:`${pct}%`, background:color, borderRadius:'var(--radius-xs)', transition:'width 0.6s' }}/>}
      </div>
    </div>
  );
}



// `flash` pulses the drawn ring in the violet Identify uses (#860), so the
// picture flashes in step with the real Echo's ring. The colour lives here with
// the rest of the ring's literal colours: it is the LED's own, not chrome.
function LedRing({ state, size = 120, flash = false }) {
  const flashColor = flash ? '#9646ff' : null;
  const cx = size / 2, cy = size / 2, r = size * 0.38;
  const stateKey = state?.key || 'idle';
  const stateColor = state?.dot || '#aaaaaa';
  const isPending = stateKey === 'pending';
  const isOffline = stateKey === 'offline';

  const ledColor = flashColor ? flashColor
                 : isPending ? '#c8c8c8'
                 : isOffline ? '#d4703a'
                 : stateKey === 'muted' ? '#c04040'
                 : stateKey === 'speaking' ? '#4080d0'
                 : stateKey === 'listening' ? '#40906a'
                 : stateKey === 'thinking' ? '#a08020'
                 : '#3a4a30';

  const shouldPulse = isPending || isOffline || !!flashColor;
  const circumference = 2 * Math.PI * (size * 0.38);
  const segLen = circumference / 12 * 0.72;
  const gapLen = circumference / 12 * 0.28;

  return (
    <svg width={size} height={size} style={{ display: 'block', flexShrink: 0 }}>
      <defs>
        <radialGradient id={`shell-${size}`} cx="38%" cy="32%" r="65%">
          <stop offset="0%" stopColor="#505050"/>
          <stop offset="55%" stopColor="#2c2c2c"/>
          <stop offset="100%" stopColor="#181818"/>
        </radialGradient>
        <radialGradient id={`inner-${size}`} cx="42%" cy="36%" r="58%">
          <stop offset="0%" stopColor="#383838"/>
          <stop offset="100%" stopColor="#202020"/>
        </radialGradient>
        <filter id={`glow-${size}`} x="-60%" y="-60%" width="220%" height="220%">
          <feGaussianBlur stdDeviation="2.5" result="blur"/>
          <feMerge><feMergeNode in="blur"/><feMergeNode in="SourceGraphic"/></feMerge>
        </filter>
        <clipPath id={`clip-${size}`}><circle cx={cx} cy={cy} r={size*0.47}/></clipPath>
      </defs>
      <circle cx={cx} cy={cy} r={size*0.49} fill="#0d0d0d"/>
      <circle cx={cx} cy={cy} r={size*0.47} fill={`url(#shell-${size})`}/>
      <circle cx={cx} cy={cy} r={size*0.47} fill="none" stroke="rgba(255,255,255,0.07)" strokeWidth="1.2"/>
      <g clipPath={`url(#clip-${size})`}>
        <circle cx={cx} cy={cy} r={r} fill="none" stroke="#0b0b0b" strokeWidth={size*0.065}/>
        <circle cx={cx} cy={cy} r={r} fill="none"
          stroke={ledColor} strokeWidth={size*0.045}
          strokeDasharray={`${segLen} ${gapLen}`}
          transform={`rotate(-90 ${cx} ${cy})`}
          filter={stateKey !== 'idle' || flashColor ? `url(#glow-${size})` : undefined}
          style={flashColor ? { animation: 'em-identify 0.6s ease-in-out infinite' }
               : shouldPulse ? { animation: 'ledpulse 1.8s ease-in-out infinite' } : undefined}
        />
        <circle cx={cx} cy={cy} r={r} fill="none"
          stroke="#141414" strokeWidth={size*0.065}
          strokeDasharray={`1.5 ${circumference/12 - 1.5}`}
          transform={`rotate(-90 ${cx} ${cy})`}
        />
      </g>
      <circle cx={cx} cy={cy} r={size*0.36} fill={`url(#inner-${size})`}/>
      <circle cx={cx} cy={cy} r={size*0.36} fill="none" stroke="rgba(255,255,255,0.04)" strokeWidth="0.8"/>
      <circle cx={cx} cy={cy} r={size*0.09} fill={stateColor} style={{ transition: 'fill 0.4s' }}
        filter={stateKey !== 'idle' ? `url(#glow-${size})` : undefined}/>
      <ellipse cx={cx - size*0.07} cy={cy - size*0.08} rx={size*0.09} ry={size*0.055} fill="rgba(255,255,255,0.06)"/>
    </svg>
  );
}

// ─── Shell terminal ───────────────────────────────────────────────────────────

// Real terminal (xterm.js) over the device shell WebSocket.
//
// Mode is decided by the controller's shell_meta message (sent before any
// shell bytes):
//   pty:true  — device attached sh to a pseudo-terminal. Keystrokes go
//               raw in framed binary messages (0x00 = stdin, 0x01 =
//               resize cols/rows u16 BE); mksh does echo, line editing,
//               prompts, and full-screen apps (top, vi) work.
//   pty:false — pre-PTY firmware: raw pipe, no echo, no framing. Local
//               echo + line buffering emulate the old input box.
function Shell({ deviceId, token, height = 320 }) {
  const containerRef = useRef(null);

  useEffect(() => {
    const term = new window.Terminal({
      fontSize: 12,
      fontFamily: "'DM Mono', monospace",
      cursorBlink: true,
      scrollback: 5000,
      theme: {
        background: '#1c1f18', foreground: '#c8d4b0',
        cursor: '#9aba80', cursorAccent: '#1c1f18',
        selectionBackground: '#3a4430',
      },
    });
    const fit = new window.FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(containerRef.current);
    fit.fit();
    // Take the caret straight away. Shell is mounted only while the Console
    // tab is selected (see `tab === 'console'`), so this component existing
    // IS the user asking for a terminal — there is nothing else on the tab
    // that could reasonably want focus, and without it every visit starts
    // with a click that does nothing except tell xterm you meant it.
    term.focus();

    const sock = new WebSocket(ingressWebSocketUrl(`/api/devices/${deviceId}/shell?token=${token}`));
    sock.binaryType = 'arraybuffer';

    let pty = null;    // null until shell_meta arrives
    let lineBuf = '';  // legacy-mode local line buffer

    const sendResize = () => {
      if (pty !== true || sock.readyState !== 1) return;
      const b = new Uint8Array(5);
      b[0] = 0x01;
      b[1] = term.cols >> 8; b[2] = term.cols & 0xff;
      b[3] = term.rows >> 8; b[4] = term.rows & 0xff;
      sock.send(b);
    };

    sock.onopen = () => term.write(`\x1b[2mshell — ${deviceId}\x1b[0m\r\n`);
    sock.onmessage = e => {
      if (typeof e.data === 'string') {
        try {
          const m = JSON.parse(e.data);
          if (m.type === 'shell_meta') {
            pty = !!m.pty;
            if (pty) sendResize();
            else term.write('\x1b[2m[firmware has no PTY support — line mode; update the device for a full terminal]\x1b[0m\r\n');
            return;
          }
        } catch {}
        term.write(e.data);
        return;
      }
      term.write(new Uint8Array(e.data));
    };
    sock.onclose = () => term.write('\r\n\x1b[2mdisconnected\x1b[0m\r\n');
    sock.onerror = () => term.write('\r\n\x1b[31mconnection error\x1b[0m\r\n');

    const dataSub = term.onData(d => {
      if (sock.readyState !== 1) return;
      if (pty === true) {
        const enc = new TextEncoder().encode(d);
        const b = new Uint8Array(enc.length + 1);
        b[0] = 0x00;
        b.set(enc, 1);
        sock.send(b);
      } else {
        // Legacy pipe: sh has no TTY, so echo and line editing happen here.
        for (const ch of d) {
          if (ch === '\r') { term.write('\r\n'); sock.send(lineBuf + '\n'); lineBuf = ''; }
          else if (ch === '\x7f') { if (lineBuf) { lineBuf = lineBuf.slice(0, -1); term.write('\b \b'); } }
          else if (ch === '\x03') { sock.send('\x03'); term.write('^C\r\n'); lineBuf = ''; }
          else if (ch >= ' ') { lineBuf += ch; term.write(ch); }
        }
      }
    });
    const resizeSub = term.onResize(() => sendResize());
    const ro = new ResizeObserver(() => { try { fit.fit(); } catch {} });
    ro.observe(containerRef.current);

    return () => {
      ro.disconnect();
      dataSub.dispose();
      resizeSub.dispose();
      sock.close();
      term.dispose();
    };
  }, [deviceId]);

  return (
    <div style={{ background: '#1c1f18', border: '1px solid #1a1c16', borderRadius: 6, boxShadow: 'inset 0 2px 6px rgba(0,0,0,0.6)', padding: 10, height }}>
      <div ref={containerRef} style={{ height: '100%', width: '100%' }}/>
    </div>
  );
}

// ─── Turn observability (Status tab) ─────────────────────────────────────────
// Stat tiles + a stage-breakdown bar per recent turn. Colors validated
// (dataviz six-checks) against the panel surface #dfdbd3: CVD ΔE 26.3,
// contrast ≥3:1, chroma ≥0.1. Identity is never color-alone: legend + the
// tooltip name each stage.
const TURN_STAGES = [
  { key: 'listen',     label: 'Listening',  color: '#4468a8' },
  { key: 'transcribe', label: 'Transcribe', color: '#1f8a55' },
  { key: 'respond',    label: 'Respond',    color: '#96660a' },
];

function turnSegments(t) {
  // Stage durations from the trace timestamps; -1 = never reached.
  const vad = t.vad_end_ms >= 0 ? t.vad_end_ms : -1;
  const stt = t.stt_ms     >= 0 ? t.stt_ms     : -1;
  const tts = t.tts_url_ms >= 0 ? t.tts_url_ms : -1;
  const listen     = vad >= 0 ? vad : Math.max(t.total_ms || 0, 0);
  const transcribe = (stt >= 0 && vad >= 0) ? Math.max(stt - vad, 0) : 0;
  const respond    = (tts >= 0 && stt >= 0) ? Math.max(tts - stt, 0) : 0;
  return { listen, transcribe, respond, shown: listen + transcribe + respond };
}

function WakeSampleReview({ deviceId, isAdmin, keep }) {
  const [samples, setSamples] = useState([]);
  const [playing, setPlaying] = useState(null);
  const [zipError, setZipError] = useState('');
  const audioRef = useRef(null);
  const urlsRef = useRef({});
  const mono = "var(--font-mono)";

  const load = async () => {
    if (!isAdmin) return;
    try { setSamples(await API.get(`/api/devices/${deviceId}/wake-samples?limit=${keep ?? 50}`) || []); }
    catch {}
  };
  useEffect(() => {
    load();
    const timer = setInterval(load, 5000);
    return () => {
      clearInterval(timer);
      if (audioRef.current) audioRef.current.pause();
      Object.values(urlsRef.current).forEach(URL.revokeObjectURL);
      urlsRef.current = {};
    };
  }, [deviceId, isAdmin, keep]);

  const sampleUrl = async sample => {
    if (urlsRef.current[sample.id]) return urlsRef.current[sample.id];
    try {
      const url = URL.createObjectURL(await API.blob(
        `/api/devices/${deviceId}/wake-samples/${sample.id}/audio`));
      urlsRef.current[sample.id] = url;
      return url;
    } catch { return null; }
  };
  const play = async sample => {
    if (audioRef.current) audioRef.current.pause();
    if (playing === sample.id) { audioRef.current = null; setPlaying(null); return; }
    const url = await sampleUrl(sample);
    if (!url) return;
    const audio = new Audio(url);
    audioRef.current = audio;
    audio.onended = audio.onerror = () => setPlaying(p => p === sample.id ? null : p);
    setPlaying(sample.id);
    audio.play().catch(() => setPlaying(null));
  };
  const label = async (sample, value) => {
    try {
      await API.patch(`/api/devices/${deviceId}/wake-samples/${sample.id}`, { label: value });
      setSamples(rows => rows.map(row => row.id === sample.id ? { ...row, label: value } : row));
    } catch {}
  };
  const remove = async sample => {
    if (!window.confirm('Delete this saved wake sample?')) return;
    try {
      await API.del(`/api/devices/${deviceId}/wake-samples/${sample.id}`);
      setSamples(rows => rows.filter(row => row.id !== sample.id));
      if (urlsRef.current[sample.id]) URL.revokeObjectURL(urlsRef.current[sample.id]);
      delete urlsRef.current[sample.id];
    } catch {}
  };
  const download = async sample => {
    const url = await sampleUrl(sample);
    if (!url) return;
    const a = document.createElement('a'); a.href = url;
    a.download = `wake-sample-${sample.id}.wav`; a.click();
  };
  // One archive of every retained sample, grouped one folder per label —
  // API.blob for the Bearer header, and a late revoke because the zip is too
  // big to cache in urlsRef for a button pressed once in a while.
  const downloadZip = async () => {
    setZipError('');
    try {
      const url = URL.createObjectURL(await API.blob(
        `/api/devices/${deviceId}/wake-samples/zip`));
      const a = document.createElement('a');
      a.href = url;
      a.download = `wake-samples-${deviceId}.zip`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 10_000);
    } catch (e) { setZipError(e.error || e.message || 'Could not download the samples'); }
  };

  if (!isAdmin || !samples.length) return null;
  return <div style={{ marginTop: 'var(--space-8)', borderTop: '1px solid var(--track)', paddingTop: 'var(--space-6)' }}>
    <div className="em-label" style={{ marginBottom: 'var(--space-4)', display: 'flex', alignItems: 'center' }}>
      <span style={{ flex: 1 }}>Wake-word samples · newest {keep ?? 50}</span>
      {zipError && <span role="alert" style={{ color: 'var(--error)', marginRight: 'var(--space-4)' }}>{zipError}</span>}
      <button onClick={downloadZip} title="Download every retained sample as one ZIP, grouped by label" style={{ background: 'none', border: 0, color: 'var(--text2)', cursor: 'pointer' }}>⤓ all (.zip)</button>
    </div>
    <div style={{ maxHeight: 220, overflowY: 'auto' }}>
      {samples.map(sample => <div key={sample.id} style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-4)', padding: 'var(--space-2) var(--space-1)', borderBottom: '1px solid var(--hairline)', fontFamily: mono, fontSize: 'var(--fs-sm)' }}>
        <span style={{ color: 'var(--muted)', minWidth: '16ch', flexShrink: 0, whiteSpace: 'nowrap' }}>{new Date(sample.ts * 1000).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</span>
        <button onClick={() => play(sample)} title="Play wake sample" style={{ background: 'none', border: 0, color: 'var(--text2)', cursor: 'pointer' }}>{playing === sample.id ? '▮' : '▶'}</button>
        <span style={{ flex: 1, color: 'var(--text2)' }}>{sample.kind}{sample.score != null ? ` · controller ${sample.score.toFixed(3)}` : ''}{sample.threshold != null ? ` / ${sample.threshold.toFixed(2)}` : ''}{sample.device_score != null ? ` · Echo ${sample.device_score.toFixed(3)}` : ''}{sample.trigger_source ? ` · ${sample.trigger_source}` : ''}</span>
        <select value={sample.label} onChange={e => label(sample, e.target.value)} aria-label="Wake sample label" className="em-inset em-input"
          style={{ '--em-inset-pad': 'var(--space-1) var(--space-3)', '--em-inset-radius': 'var(--radius-sm)', fontSize: 'var(--fs-sm)', maxWidth: 105 }}>
          <option value="unreviewed">Review…</option><option value="wake">Wake word</option><option value="not_wake">Not wake word</option><option value="uncertain">Unsure</option>
        </select>
        <button onClick={() => download(sample)} title="Download WAV" style={{ background: 'none', border: 0, color: 'var(--muted)', cursor: 'pointer' }}>⤓</button>
        <button onClick={() => remove(sample)} title="Delete sample" style={{ background: 'none', border: 0, color: 'var(--muted)', cursor: 'pointer' }}>×</button>
      </div>)}
    </div>
  </div>;
}

function TurnObservability({ turns, deviceId, deviceLabel, recordingsOn, nearMisses, stateLabel, stateColor, isAdmin, keep }) {
  const [hover, setHover] = useState(null); // index into `recent`
  const mono = "var(--font-mono)";

  // Saved utterances — play in place or download the WAV. Both go through
  // one fetched object URL per turn (API.blob; see the auth note there), so
  // playing then downloading costs one transfer, not two.
  const [playing, setPlaying] = useState(null);   // turn_id currently sounding
  const [gone, setGone]       = useState(() => new Set()); // 404 = pruned
  const audioRef = useRef(null);
  const urlsRef  = useRef({});    // turn_id -> object URL

  const stopAudio = () => {
    if (audioRef.current) { audioRef.current.pause(); audioRef.current = null; }
    setPlaying(null);
  };

  // Retention is a small per-device file count, far shorter than the turn
  // history, so a row naming a recording that no longer exists is ordinary.
  // Mark it gone and drop its controls rather than surfacing an error.
  const audioUrl = async t => {
    if (urlsRef.current[t.turn_id]) return urlsRef.current[t.turn_id];
    try {
      const url = URL.createObjectURL(await API.blob(
        `/api/devices/${deviceId}/turns/${t.turn_id}/audio`));
      urlsRef.current[t.turn_id] = url;
      return url;
    } catch {
      setGone(g => new Set(g).add(t.turn_id));
      return null;
    }
  };

  const toggleAudio = async t => {
    const wasPlaying = playing === t.turn_id;
    stopAudio();
    if (wasPlaying) return;
    const url = await audioUrl(t);
    if (!url) return;
    const el = new Audio(url);
    el.onended = el.onerror = () => setPlaying(p => (p === t.turn_id ? null : p));
    audioRef.current = el;
    setPlaying(t.turn_id);
    el.play().catch(() => setPlaying(p => (p === t.turn_id ? null : p)));
  };

  const downloadAudio = async t => {
    const url = await audioUrl(t);
    if (!url) return;
    const when = new Date(t.ts * 1000).toISOString().slice(0, 19).replace(/[:T]/g, '');
    const a = document.createElement('a');
    a.href = url;
    a.download = `${(deviceLabel || deviceId).replace(/[^A-Za-z0-9]+/g, '-').toLowerCase()}-${when}.wav`;
    a.click();
  };

  useEffect(() => () => {
    stopAudio();
    // Object URLs pin their blob in memory until revoked — a few minutes on
    // the Activity tab would otherwise leak every recording played.
    Object.values(urlsRef.current).forEach(URL.revokeObjectURL);
    urlsRef.current = {};
  }, []);

  // Recordings and transcripts are admin-only — the server enforces it
  // (require_admin on the audio route, stt_text stripped from /turns);
  // this just avoids offering controls that would 404.
  const anyAudio = isAdmin && turns.some(t => t.audio_file);

  const ok = turns.filter(t => t.outcome === 'ok');
  const successPct = turns.length ? Math.round(ok.length / turns.length * 100) : null;
  const replies = ok.map(t => t.tts_url_ms).filter(v => v >= 0).sort((a, b) => a - b);
  const medianReply = replies.length ? replies[Math.floor(replies.length / 2)] : null;
  const fmtS = ms => (ms / 1000).toFixed(1) + 's';

  // All buffered turns (up to 50), newest first — rendered inside their own
  // scrollable box so a long history never scrolls the stat tiles (or the
  // rest of the tab) out of view.
  const recent = turns.slice().reverse();
  // Which word woke each turn (#112): a column only once the list holds
  // turns from more than one, so a one-word Echo's rows are unchanged.
  const showWord = new Set(recent.map(t => t.wake_model).filter(Boolean)).size > 1;
  const scale = Math.max(3000, ...recent.map(t => turnSegments(t).shown));

  return (
    <div>
      {/* Stat tiles */}
      <div style={{ display: 'flex', gap: 'var(--space-6)', alignItems: 'flex-end', flexWrap: 'wrap', marginBottom: 'var(--space-8)' }}>
        <Lcd label="State" value={stateLabel} color={stateColor} size={16}/>
        <Lcd label="Turns (last 50)" value={turns.length} color="var(--lcd-green)" size={16}/>
        <Lcd label="Success" value={successPct != null ? successPct + '%' : '—'}
             color={successPct == null ? 'var(--lcd-dim)' : successPct >= 80 ? 'var(--lcd-green)' : 'var(--lcd-amber)'} size={16}/>
        <Lcd label="Median reply" value={medianReply != null ? fmtS(medianReply) : '—'} color="var(--lcd-dim)" size={16}/>
        <Lcd label="Near-misses" value={nearMisses != null ? nearMisses : '—'}
             color={nearMisses > 0 ? 'var(--lcd-amber)' : 'var(--lcd-dim)'} size={16}/>
        <Lcd label="Underruns" value={turns.reduce((s, t) => s + (t.underruns || 0), 0)}
             color={turns.some(t => t.underruns > 0) ? 'var(--lcd-amber)' : 'var(--lcd-dim)'} size={16}/>
      </div>

      {recent.length === 0 ? (
        <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--muted)' }}>
          No voice turns recorded yet — history starts when the device is next used.
        </div>
      ) : (
        <div style={{ position: 'relative' }}>
          {/* Legend */}
          <div style={{ display: 'flex', gap: 'var(--space-7)', marginBottom: 'var(--space-5)' }}>
            {TURN_STAGES.map(s => (
              <span key={s.key} style={{ display: 'inline-flex', alignItems: 'center', gap: 'var(--space-2)', fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--text2)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)' }}>
                <span style={{ width: 8, height: 8, borderRadius: 'var(--radius-xs)', background: s.color, display: 'inline-block' }}/>
                {s.label}
              </span>
            ))}
            {(recordingsOn || anyAudio) && (
              <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', marginLeft: 'auto' }}>
                ▶ hear the mic{anyAudio ? '' : ' — next turn'}
              </span>
            )}
          </div>

          {/* One stacked bar per turn, newest first — own scroll container */}
          <div style={{ maxHeight: 230, overflowY: 'auto', paddingRight: 'var(--space-2)' }}>
          {recent.map((t, i) => {
            const seg = turnSegments(t);
            const time = new Date(t.ts * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
            const failed = t.outcome !== 'ok';
            return (
              <div key={i}
                onMouseEnter={() => setHover(i)} onMouseLeave={() => setHover(null)}
                style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-5)', padding: 'var(--space-2) 0', cursor: 'default', background: hover === i ? 'var(--hairline)' : 'transparent', borderRadius: 'var(--radius-sm)' }}>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)', minWidth: '8ch', flexShrink: 0, textAlign: 'right', whiteSpace: 'nowrap' }}>{time}</span>
                <div style={{ flex: 1, display: 'flex', height: 14, alignItems: 'stretch' }}>
                  {TURN_STAGES.map(s => seg[s.key] > 0 && (
                    <div key={s.key} style={{
                      width: `${seg[s.key] / scale * 100}%`, background: s.color,
                      borderRadius: 'var(--radius-xs)', marginRight: 'var(--space-1)', minWidth: 3,
                    }}/>
                  ))}
                </div>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--text2)', width: 34, flexShrink: 0 }}>{fmtS(seg.shown)}</span>
                {showWord && (
                  <span title={t.wake_model || 'not a wake word'} style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--text2)', ..._ROW_TEXT, flex: '0 0 12ch' }}>
                    {t.wake_model ? wwModelLabel(t.wake_model) : ''}
                  </span>
                )}
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-2xs)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', width: '18ch', whiteSpace: 'nowrap', flexShrink: 0, color: failed ? 'var(--warn)' : 'var(--ok)' }}>
                  {t.outcome === 'ok' ? 'ok' : (t.outcome || '?').replace(/_/g, ' ')}
                </span>
                {/* Saved utterance: listen in place, or download the WAV.
                    The slot is reserved even when a turn has no recording so
                    the columns stay aligned as the retention window rolls. */}
                <span style={{ width: 34, flexShrink: 0, display: 'flex', gap: 'var(--space-2)', justifyContent: 'flex-end' }}>
                  {isAdmin && t.audio_file && !gone.has(t.turn_id) && (<>
                    <button onClick={() => toggleAudio(t)}
                      title={playing === t.turn_id ? 'Stop' : 'Play the mic audio for this turn'}
                      style={{ background: 'none', border: 'none', padding: 0, cursor: 'pointer', fontSize: 'var(--fs-sm)', lineHeight: 1, color: playing === t.turn_id ? 'var(--warn)' : 'var(--text2)' }}>
                      {playing === t.turn_id ? '▮' : '▶'}
                    </button>
                    <button onClick={() => downloadAudio(t)} title="Download the WAV"
                      style={{ background: 'none', border: 'none', padding: 0, cursor: 'pointer', fontSize: 'var(--fs-sm)', lineHeight: 1, color: 'var(--muted)' }}>⤓</button>
                  </>)}
                </span>
              </div>
            );
          })}
          </div>

          {/* Hover detail */}
          {hover != null && recent[hover] && (() => {
            const t = recent[hover]; const seg = turnSegments(t);
            return (
              <div style={{ marginTop: 'var(--space-5)', background: 'var(--hairline)', border: '1px solid var(--track)', borderRadius: 'var(--radius-md)', padding: 'var(--space-4) var(--space-6)', fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--text2)', lineHeight: 1.7 }}>
                <span style={{ color: 'var(--muted)' }}>{t.trigger}</span>
                {' · '}listening {fmtS(seg.listen)} · transcribe {fmtS(seg.transcribe)} · respond {fmtS(seg.respond)} · total {fmtS(Math.max(t.total_ms, 0))}
                {t.wake_model ? <><br/>wake {wwModelLabel(t.wake_model)} score {t.wake_score?.toFixed(3)} (thr {t.wake_threshold?.toFixed(2)}) · noise floor {t.noise_floor?.toFixed(4)}</> : null}
                {t.underruns != null ? <>{t.wake_model ? ' · ' : <br/>}underruns <span style={{ color: t.underruns > 0 ? 'var(--warn)' : 'inherit' }}>{t.underruns}</span></> : null}
                {t.stt_text ? <><br/>“{t.stt_text.length > 90 ? t.stt_text.slice(0, 90) + '…' : t.stt_text}”</> : null}
              </div>
            );
          })()}
        </div>
      )}
      <WakeSampleReview deviceId={deviceId} isAdmin={isAdmin} keep={keep}/>
    </div>
  );
}

// ─── Connectivity tab ─────────────────────────────────────────────────────────
// Per-device WiFi: shows the current connection and drives the safe network
// switch (device-side executor with auto-rollback — see internal/wifi in the
// firmware). The change is fire-and-forget from here: POST returns 202, the
// device drops off while it switches, and the outcome arrives as a
// device_update event carrying device.wifi.{pending,last_result}.

function ConnectivityTab({ device, row, isAdmin }) {
  const [networks, setNetworks]   = useState(null);   // null = never scanned
  const [scanning, setScanning]   = useState(false);
  const [scanError, setScanError] = useState('');
  const [ssid, setSsid]           = useState('');
  const [psk, setPsk]             = useState('');
  const [showPsk, setShowPsk]     = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [submitError, setSubmitError] = useState('');

  const s       = device.stats || null;
  const wifi    = device.wifi || {};
  const pending = wifi.pending || null;
  const result  = wifi.last_result || null;
  const currentSsid = s?.wifiSsid || null;

  async function doScan() {
    setScanning(true); setScanError('');
    try {
      const r = await API.post(`/api/devices/${device.device_id}/wifi/scan`, {});
      setNetworks(r.networks || []);
    } catch (e) {
      setScanError(e.error || e.message || 'Scan failed');
    }
    setScanning(false);
  }

  async function doSwitch() {
    setConfirming(false); setSubmitError('');
    try {
      // ssid_hex names the network by its exact bytes when it came from the
      // device's scan (firmware that reports them); otherwise the typed name,
      // whose UTF-8 is the SSID.
      const seen = (networks || []).find(n => n.ssid === ssid && n.ssid_hex);
      await API.post(`/api/devices/${device.device_id}/wifi`,
        seen ? { ssid, ssid_hex: seen.ssid_hex, psk } : { ssid, psk });
      // Pending state arrives via the device_update push event.
    } catch (e) {
      setSubmitError(e.error || e.message || 'Request failed');
    }
  }

  const mono  = "var(--font-mono)";
  const busy  = !!pending;
  const seenNet = (networks || []).find(n => n.ssid === ssid && n.ssid_hex);
  const inputProblem = ssid
    ? (_ssidProblem(seenNet ? _hexBytes(seenNet.ssid_hex) : new TextEncoder().encode(ssid))
       || _pskProblem(psk))
    : null;
  const valid = !!ssid && !inputProblem;

  return (
    <div style={{ minHeight:'100%', display:'flex', flexDirection:'column', gap:'var(--space-8)' }}>

      {/* Outcome banners — pending wins over last result */}
      {pending && (
        <div style={{ background:'rgba(64,88,120,0.10)', border:'1px solid rgba(64,88,120,0.25)', borderRadius:'var(--radius-lg)', padding:'var(--space-6) var(--space-8)' }}>
          <div style={{ fontFamily:mono, fontSize:'var(--fs-md)', color:'var(--accent)' }}>
            Switching to “{pending.ssid}” — the device will drop offline while it changes network.
          </div>
          <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)', marginTop:'var(--space-2)' }}>
            If it can't associate, get an IP, or reach this controller, it rolls back to the previous
            network automatically and reports the failure here (allow ~2 minutes).
          </div>
        </div>
      )}
      {!pending && result && (
        <div style={{ background: result.ok ? 'rgba(40,96,64,0.08)' : 'rgba(192,96,26,0.08)', border:`1px solid ${result.ok ? 'rgba(40,96,64,0.25)' : 'rgba(192,96,26,0.3)'}`, borderRadius:'var(--radius-lg)', padding:'var(--space-6) var(--space-8)' }}>
          <div style={{ fontFamily:mono, fontSize:'var(--fs-md)', color: result.ok ? 'var(--ok)' : 'var(--warn)' }}>
            {result.ok
              ? `Switched to “${result.ssid}” successfully.`
              : `Change to “${result.ssid}” failed — previous network restored.`}
          </div>
          {!result.ok && result.error && (
            <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)', marginTop:'var(--space-2)' }}>{result.error}</div>
          )}
        </div>
      )}

      <div className="em-grid2" style={{ display:'grid', gridTemplateColumns:'1fr 1fr', gap:'var(--space-8)', alignItems:'start' }}>
        <Panel label="Current connection">
          {row('Network', currentSsid || '—')}
          {row('IP', device.ip && device.ip !== '127.0.0.1' ? device.ip : '—')}
          <div style={{ display:'flex', justifyContent:'space-between', alignItems:'center' }}>
            <span style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)', textTransform:'uppercase', letterSpacing:'var(--tracking-label)' }}>Signal</span>
            <div style={{ display:'flex', alignItems:'center', gap:'var(--space-4)' }}>
              <span style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--text2)' }}>{s?.wifiRssi != null ? `${s.wifiRssi} dBm` : '—'}</span>
              <SignalBars rssi={s?.wifiRssi ?? null}/>
            </div>
          </div>
          {!s && <div style={{ fontFamily:mono, fontSize:'var(--fs-xs)', color:'var(--muted)', marginTop:'var(--space-4)' }}>waiting for device stats…</div>}
        </Panel>

        {isAdmin ? (
        <Panel label="Visible networks">
          <div style={{ display:'flex', alignItems:'center', gap:'var(--space-5)', marginBottom:'var(--space-4)' }}>
            <Pill small disabled={scanning || !device.connected || busy} onClick={doScan}>
              {scanning ? 'Scanning…' : networks ? 'Rescan' : 'Scan'}
            </Pill>
            {scanError && <span style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--warn)' }}>{scanError}</span>}
          </div>
          {networks && networks.length === 0 && (
            <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)' }}>No networks found.</div>
          )}
          {networks && networks.length > 0 && (
            <div style={{ maxHeight:170, overflowY:'auto' }}>
              {networks.map(n => (
                <div key={n.ssid} {...asButton(() => !busy && setSsid(n.ssid), { pressed: ssid === n.ssid, disabled: busy })}
                  style={{ display:'flex', justifyContent:'space-between', alignItems:'center', padding:'var(--space-2) var(--space-4)', borderRadius:'var(--radius-md)', cursor: busy ? 'default' : 'pointer', background: ssid === n.ssid ? 'rgba(64,88,120,0.12)' : 'transparent' }}>
                  <span title={n.ssid} style={{ fontFamily:mono, fontSize:'var(--fs-md)', color: ssid === n.ssid ? 'var(--accent)' : 'var(--text)', ..._ROW_TEXT }}>
                    {n.ssid}{n.ssid === currentSsid ? '  ← current' : ''}
                  </span>
                  <span style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)', ..._ROW_SIDE }}>{n.signal} dBm</span>
                </div>
              ))}
            </div>
          )}
        </Panel>
        ) : (
          /* The scan and switch routes are admin-only (em_routes_devices),
             so a non-admin sees why instead of buttons the server refuses. */
          <Panel label="Change network">
            <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)' }}>Changing this Echo's WiFi needs an admin account.</div>
          </Panel>
        )}
      </div>

      {isAdmin && (
      <Panel label="Change network">
        <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--muted)', marginBottom:'var(--space-6)' }}>
          The device applies the change itself and rolls back automatically if the new network doesn't
          work out — including when it connects but can't reach this controller (wrong VLAN, isolated
          guest network). The previous network is only discarded once the device reports back here.
        </div>
        <div className="em-grid2" style={{ display:'grid', gridTemplateColumns:'1fr 1fr auto', gap:'var(--space-6)', alignItems:'end' }}>
          <div>
            <div style={{ fontFamily:mono, fontSize:'var(--fs-xs)', color:'var(--text2)', letterSpacing:'var(--tracking-label)', marginBottom:'var(--space-2)' }}>SSID</div>
            <input type="text" value={ssid} disabled={busy} onChange={e => setSsid(e.target.value)}
              aria-label="SSID" placeholder="Network name" className="em-inset em-input" style={{ width:'100%' }}/>
          </div>
          <div>
            <div style={{ fontFamily:mono, fontSize:'var(--fs-xs)', color:'var(--text2)', letterSpacing:'var(--tracking-label)', marginBottom:'var(--space-2)' }}>Passphrase</div>
            <div style={{ display:'flex', gap:'var(--space-3)', alignItems:'center' }}>
              <input type={showPsk ? 'text' : 'password'} value={psk} disabled={busy} onChange={e => setPsk(e.target.value)}
                aria-label="Passphrase" placeholder="WPA passphrase (blank = open)" className="em-inset em-input" style={{ flex:1 }}/>
              <Pill small onClick={() => setShowPsk(v => !v)}>{showPsk ? 'Hide' : 'Show'}</Pill>
            </div>
          </div>
          {!confirming ? (
            <Pill accent disabled={!valid || busy || !device.connected} onClick={() => setConfirming(true)}>Switch…</Pill>
          ) : (
            <div style={{ display:'flex', gap:'var(--space-4)' }}>
              <Pill danger onClick={doSwitch}>Confirm switch</Pill>
              <Pill small onClick={() => setConfirming(false)}>Cancel</Pill>
            </div>
          )}
        </div>
        {ssid && !valid && (
          <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--warn)', marginTop:'var(--space-4)' }}>
            {inputProblem}
          </div>
        )}
        {submitError && (
          <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--warn)', marginTop:'var(--space-4)' }}>{submitError}</div>
        )}
        {!device.connected && (
          <div style={{ fontFamily:mono, fontSize:'var(--fs-sm)', color:'var(--warn)', marginTop:'var(--space-4)' }}>Device offline — connect it before changing networks.</div>
        )}
      </Panel>
      )}
    </div>
  );
}

// ─── Device detail modal ──────────────────────────────────────────────────────

function Detail({ device, token, onClose, onApprove, isAdmin, globalConfig, onDeviceConfigChange }) {
  const [tab, setTab] = useState(() => device.approved ? 'status' : 'approve');
  const [wakeModels] = useWakeModels();
  // Seed from the EFFECTIVE config, not the raw stored one — see
  // effectiveConfig(). A migrated row's stored dict is not the truth.
  const [config, setConfig] = useState(() => effectiveConfig(globalConfig, device));
  // An Echo can be opened before the fleet config has loaded. The form waits
  // for it: seeded without it, one edit then saved a section with the rest of
  // its settings missing. The seed and `configReady` change together, so the
  // form never renders a partial config.
  const [configReady, setConfigReady] = useState(!!globalConfig);
  useEffect(() => {
    if (configReady || !globalConfig) return;
    setConfig(effectiveConfig(globalConfig, device));
    setConfigReady(true);
  }, [globalConfig]);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  // Which config sections this device overrides (ids from CONFIG_SECTIONS).
  // Empty = follows the fleet entirely, which is what use_global_config
  // meant before per-section scoping.
  const [sections, setSections] = useState(device.config_sections ?? []);
  const [logs, setLogs] = useState([]);
  const [logsLoading, setLogsLoading] = useState(false);
  const [pushLog, setPushLog] = useState([]);
  const [pushing, setPushing] = useState(false);
  const [emosBusy, setEmosBusy] = useState(false);
  const [emosFile, setEmosFile] = useState(null);
  const emosFileRef = useRef(null);
  const [release, setRelease] = useState(null);
  const [checkingRelease, setCheckingRelease] = useState(false);
  // Whether the background release poll runs (#159). Defaults TRUE so a
  // failed status fetch shows nothing rather than claiming checks are off —
  // a wrong "disabled" notice sends someone to change a setting that is
  // already correct.
  const [autoChecks, setAutoChecks] = useState(true);
  const [approveLabel, setApproveLabel] = useState(device.label || '');
  const [approving, setApproving] = useState(false);
  const [localFile, setLocalFile] = useState(null);
  const [notesOpen, setNotesOpen] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [renameValue, setRenameValue] = useState(device.label || '');
  const [renameSaving, setRenameSaving] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [pairing, setPairing] = useState(false);
  const [identifying, setIdentifying] = useState(false);
  const [identifyNote, setIdentifyNote] = useState('');
  const [debloating, setDebloating] = useState(false);
  const [assets, setAssets] = useState(null);
  const [installing, setInstalling] = useState(false);
  // Wake word asset install progress: bytes confirmed sent, the file in
  // flight, the controller's own narration, and the final outcome.
  const [assetSent, setAssetSent]     = useState(0);
  const [assetNow, setAssetNow]       = useState(null);
  const [assetLog, setAssetLog]       = useState([]);
  const [assetResult, setAssetResult] = useState(null);
  const fileInputRef = useRef(null);
  const [turns, setTurns] = useState([]);
  const state = deviceState(device);
  const needsUpdate = !!device.firmware_update;

  const TABS = device.approved
    ? (isAdmin ? ['status', 'activity', 'config', 'console', 'updates', 'logs'] : ['status', 'activity', 'config', 'logs'])
    : ['approve'];

  useEffect(() => {
    if (tab === 'logs') {
      setLogsLoading(true);
      API.get(`/api/devices/${device.device_id}/logs?limit=50`)
        .then(setLogs).catch(console.error)
        .finally(() => setLogsLoading(false));
    }
    if (tab === 'updates') {
      API.get('/api/releases/latest').then(setRelease).catch(() => {});
      // Same tab-entry pattern as the asset state below: this changes only
      // when someone edits system config, so polling it would be waste.
      API.get('/api/system/status')
        .then(s => setAutoChecks(s.update_checks_enabled !== false))
        .catch(() => {});
      // Asset state costs a device shell round trip, so it is fetched on tab
      // entry rather than polled — unlike a release, it only changes when
      // someone acts on it here.
      API.get(`/api/devices/${device.device_id}/oww_assets`)
        .then(setAssets).catch(() => setAssets(null));
    }
  }, [tab, device.device_id]);

  // Keep asking while the Updates tab is open.
  //
  // It used to fetch exactly once on tab entry, so a tab left open never
  // learned about a new release and "there's an update" appeared to require
  // pressing Check now. The Activity tab already refreshes on a timer for the
  // same reason; this is that pattern. 30s rather than Activity's 10s because
  // releases are hours apart, and the server side now returns fresh data
  // rather than a stale cache, so each poll is worth something.
  useEffect(() => {
    if (tab !== 'updates') return;
    let live = true;
    const iv = setInterval(() => {
      API.get('/api/releases/latest')
        .then(r => { if (live) setRelease(r); })
        .catch(() => {});
    }, 30000);
    return () => { live = false; clearInterval(iv); };
  }, [tab, device.device_id]);

  // Turn observability — fetch on Activity tab entry, refresh every 10s while
  // the tab is open (turn history is in-memory on the controller).
  useEffect(() => {
    if (tab !== 'activity') return;
    let live = true;
    const load = () => API.get(`/api/devices/${device.device_id}/turns`)
      .then(t => { if (live) setTurns(Array.isArray(t) ? t : []); })
      .catch(() => {});
    load();
    const iv = setInterval(load, 10000);
    return () => { live = false; clearInterval(iv); };
  }, [tab, device.device_id]);

  function setConf(k, v) { setConfig(c => ({ ...c, [k]: v })); setDirty(true); }

  async function doCheckRelease() {
    setCheckingRelease(true);
    try {
      // POST /api/releases/check force-polls GitHub directly, bypassing
      // both the 60s in-memory cache and the (default 1h) DB cache that
      // GET /api/releases/latest reads from. That route exists already
      // but nothing in the dashboard called it — this is the only place
      // that does.
      const rel = await API.post('/api/releases/check', {});
      setRelease(rel);
    } catch(e) {
      alert(e.error || 'Release check failed');
    }
    setCheckingRelease(false);
  }

  async function pushConfig() {
    setSaving(true);
    try {
      // Send the scoping plus the full effective config. The controller
      // keeps only the values belonging to overridden sections, so sending
      // everything is safe and keeps the clobber guard satisfied (it sees no
      // in-scope key going missing).
      const body = { config_sections: sections, ...config };
      const res = await API.post(`/api/devices/${device.device_id}/config`, body);
      setDirty(false);
      // Keep parent device list in sync so re-opening the modal is consistent
      if (onDeviceConfigChange) {
        onDeviceConfigChange(device.device_id, {
          config: res.config,
          config_sections: res.config_sections,
          use_global_config: res.use_global_config,
        });
      }
    } catch(e) { alert(e.error || 'Failed to push config'); }
    setSaving(false);
  }

  async function doPair() {
    // Answers the device's own request (its owner held the action button).
    // The controller issues a fresh token and the CA, and the device
    // reconnects over wss; the row clears on the next refresh.
    setPairing(true);
    try {
      await API.post(`/api/devices/${device.device_id}/pair`, {});
    } catch(e) { alert(e.error || 'Pairing failed'); }
    setTimeout(() => setPairing(false), 15000);
  }

  async function doIdentify() {
    // Flashes this Echo's whole ring for 30s (#860) so a row can be matched to
    // the device in front of you. The firmware takes it above everything else,
    // muted or mid-turn included. The controller refuses with a reason only
    // when the Echo is offline or its firmware lacks identify_ring, and the
    // reason is shown, never swallowed: a button that appears to work and
    // lights nothing is worse than none.
    setIdentifying(true);
    setIdentifyNote('');
    try {
      const r = await API.post(`/api/devices/${device.device_id}/identify`, {});
      setTimeout(() => setIdentifying(false), (r.seconds || 30) * 1000);
    } catch(e) {
      setIdentifyNote(e.error || 'Identify failed');
      setIdentifying(false);
    }
  }

  async function doDebloat() {
    // Re-applies both debloat halves: syncs the boot script and hides any
    // package added to the list since this device was provisioned. Needed
    // because the OTA-time sync cannot reach a device already running the
    // latest firmware. Idempotent, and the daemon stops for PERSISTENT
    // packages only take hold on the next reboot — hence the wording.
    setDebloating(true);
    try {
      await API.post(`/api/devices/${device.device_id}/debloat`, {});
      alert('Debloat re-applied. Newly hidden packages stop at the next device reboot — '
            + 'watch the device log for details.');
    } catch(e) { alert(e.error || 'Debloat failed'); }
    setTimeout(() => setDebloating(false), 8000);
  }

  async function doInstallAssets() {
    // Up to ~15MB over the shell plane, which is minutes on a marginal link —
    // far too long to sit behind a spinner and then a browser alert().
    //
    // The POST does not return until the whole sync is done, so its own
    // response cannot drive a bar. The controller narrates each file to the
    // device log as it goes (`_sync_oww_assets.say`), and those lines arrive
    // on the events socket — so progress is derived by watching for its
    // "sending <name> (<n>MB)…" line and charging that file's bytes to the
    // total as it completes. Byte-weighted, not file-count: the runtime is
    // 12.3MB of a ~15MB job, so counting files would jump 0→50% for the
    // trivial half and then appear frozen for the long one.
    const sizes = Object.fromEntries((assets?.required || []).map(a => [a.name, a.size]));
    const queue = (assets?.missing || []).slice();
    const total = queue.reduce((n, name) => n + (sizes[name] || 0), 0);

    setInstalling(true);
    setAssetResult(null);
    setAssetLog([]);
    setAssetSent(0);
    setAssetNow(queue.length ? null : 'Checking what the device needs…');

    let sent = 0, current = null;
    const unsub = subscribeDeviceLog((id, entry) => {
      if (id !== device.device_id) return;
      const m = /^Wake word assets: (.*)$/.exec(entry.message || '');
      if (!m) return;
      const text = m[1];
      setAssetLog(l => [...l.slice(-40), { level: entry.level, text }]);
      const sending = /^sending (\S+)/.exec(text);
      if (sending) {
        // The previously-announced file is done once the next one starts.
        if (current) { sent += sizes[current] || 0; setAssetSent(sent); }
        current = sending[1];
        setAssetNow(current);
      }
    });

    try {
      const res = await API.post(`/api/devices/${device.device_id}/oww_assets`, {});
      const n = (res.pushed || []).length;
      setAssetSent(total);
      setAssetNow(null);
      setAssetResult({ ok: true, text: n === 0
        ? 'Already up to date — nothing needed installing.'
        : `Installed ${n} file${n === 1 ? '' : 's'}.` });
      setAssets(await API.get(`/api/devices/${device.device_id}/oww_assets`));
    } catch(e) {
      setAssetNow(null);
      // Partial progress is left on screen deliberately: which file it died on
      // is the useful part, and md5-then-rename means nothing half-written was
      // left behind to worry about.
      setAssetResult({ ok: false, text: e.error || 'Install failed.' });
    } finally {
      unsub();
      setInstalling(false);
    }
  }

  async function doUpdate() {
    setPushing(true); setPushLog(['Fetching latest release from GitHub…']);
    try {
      const res = await API.post(`/api/devices/${device.device_id}/update`, {});
      setPushLog(l => [...l, `Deploying ${res.version} — waiting for reconnect…`]);
      _pollReconnect(res.version, device.firmware_ver);
    } catch(e) {
      setPushLog([`Error: ${e.error || 'Update failed'}`]);
      setPushing(false);
    }
  }

  async function doLocalDeploy() {
    if (!localFile) return;
    setPushing(true); setUploading(true);
    setPushLog([`Uploading ${localFile.name} (${(localFile.size/1024).toFixed(0)} KB)…`]);
    try {
      const up = await API.upload('/api/releases/upload', localFile);
      setUploading(false);
      setPushLog(l => [...l, `✓ Upload complete${up.version ? ` — ${up.version}` : ''}`]);

      // Ask BEFORE spending a reboot and a slot on a binary the device is
      // already running. The server refuses this too, so declining here is a
      // convenience rather than the guard; what it buys is being told at the
      // point of deciding instead of after. Re-flashing the same version is a
      // real repair for a corrupt slot, so it is a question and not a wall.
      let force = false;
      if (up.version && up.version === device.firmware_ver) {
        if (!confirm(`${device.label || device.device_id} is already running ${up.version}.\n\nInstall it again anyway?`)) {
          setPushLog(l => [...l, 'Cancelled — device already running this build.']);
          setPushing(false);
          return;
        }
        force = true;
      }

      setPushLog(l => [...l, 'Deploying…']);
      let res;
      try {
        res = await API.post(`/api/devices/${device.device_id}/update`, { upload_token: up.upload_token, force });
      } catch (e) {
        // The server refuses a downgrade without force; ask, as for a re-flash.
        if (e.error !== 'ahead_of_release') throw e;
        if (!confirm(`${device.label || device.device_id} runs ${device.firmware_ver}, newer than ${up.version}.\n\nDowngrade it anyway?`)) {
          setPushLog(l => [...l, 'Cancelled — device runs a newer build.']);
          setPushing(false);
          return;
        }
        res = await API.post(`/api/devices/${device.device_id}/update`, { upload_token: up.upload_token, force: true });
      }
      // The picker has done its job — the bytes are on the controller and the
      // deploy is running from the upload token, not from this File handle.
      // Leaving the filename sitting there invites a second Deploy click on a
      // build that is already installing, and the panel then reads as though
      // something is still pending when nothing is.
      setLocalFile(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
      setPushLog(l => [...l, `Deploying ${res.version} — waiting for reconnect…`]);
      _pollReconnect(res.version, device.firmware_ver);
    } catch(e) {
      setUploading(false);
      setPushLog(l => [...l, `Error: ${e.error || 'Deploy failed'}`]);
      setPushing(false);
    }
  }

  // priorVersion is what the device was running BEFORE this push, and it is
  // what makes "rolled back" a claim rather than a guess. The old code
  // inferred a rollback from `firmware_ver !== targetVersion` alone, which is
  // only sound when the target is known to be exactly what the device will
  // report — true for a release, false for a local build.
  //
  // It was false in the way that matters: _extract_binary_version knew only
  // the old date-based scheme, so a clean-tree local build got a synthetic
  // `local-<timestamp>` label that the device could never report back. Every
  // such deploy therefore succeeded and announced "auto-rolled back", which
  // is worse than announcing nothing — the natural response to being told a
  // deploy reverted is to stop using the feature.
  //
  // With the prior version in hand the three outcomes are distinguishable:
  // back on the target is success, back on what it had before is a genuine
  // rollback, anything else is unexpected and says so rather than guessing.
  function _pollReconnect(targetVersion, priorVersion) {
    let attempts = 0;
    let wasDisconnected = false;
    const poll = setInterval(async () => {
      attempts++;
      try {
        const devices = await API.get('/api/devices');
        const d = devices.find(x => x.device_id === device.device_id);
        // Track when the device goes offline during the restart cycle.
        // The rollback check must only fire after observing a disconnect —
        // otherwise it triggers mid-transfer while the device is still
        // connected and running the old firmware.
        if (!d?.connected) wasDisconnected = true;
        if (d?.connected && d?.firmware_ver === targetVersion) {
          setPushLog(l => [...l, `✓ Running ${targetVersion}`, '✓ Update complete']);
          clearInterval(poll); setPushing(false); setLocalFile(null);
        } else if (d?.update_error && !d?.update_in_progress) {
          // Controller recorded a terminal failure (transfer failed, slot
          // detect failed, exception…) — report it now instead of letting
          // the poll run out its 2-minute timeout.
          setPushLog(l => [...l, `✗ ${d.update_error}`]);
          clearInterval(poll); setPushing(false);
        } else if (wasDisconnected && d?.connected && d?.firmware_ver && d.firmware_ver !== targetVersion) {
          // Back on what it was running before = the supervisor flipped the
          // symlink after three fast exits. That is the only case that
          // earns the word "rolled back".
          const rolledBack = priorVersion && d.firmware_ver === priorVersion;
          setPushLog(l => [...l, rolledBack
            ? `⚠ Device reconnected on ${d.firmware_ver} — auto-rolled back`
            // Not the target and not the old one either. Most often the
            // deploy WORKED and the label was wrong: a binary whose version
            // the controller could not read is labelled local-<timestamp>,
            // which the device will never report. Say what was seen and what
            // was expected, and let the reader judge — asserting a rollback
            // here is what made a successful deploy look like a failure.
            : `Device reconnected on ${d.firmware_ver} (expected ${targetVersion})`
              + (String(targetVersion).startsWith('local-')
                  ? ' — the label was generated because the binary carried no'
                    + ' readable version; if the version above is the build you'
                    + ' pushed, this succeeded'
                  : '')]);
          clearInterval(poll); setPushing(false);
        } else if (attempts > 40) {
          setPushLog(l => [...l, 'Timed out — check device logs']);
          clearInterval(poll); setPushing(false);
        }
      } catch(e) { clearInterval(poll); setPushing(false); }
    }, 3000);
  }

  // emOS update (#573). The controller owns every step and reports the one it
  // is on, so this only starts it and relays: there is no client-side guess
  // at the outcome to get wrong, and no attempt cap — a rollback takes ten
  // minutes and the server bounds the wait itself.
  async function doEmosUpdate(file) {
    const name = device.label || device.device_id;
    if (!confirm(`Update emOS on ${name}?\n\nThe Echo restarts and is offline for about a minute. `
        + `Keep it powered while the update runs: a power cut while the boot partition `
        + `is being written (about a second) leaves it needing TWRP and a USB cable.`)) return;
    setEmosBusy(true);
    setPushLog([file ? `Uploading ${file.name}…` : 'Starting emOS update…']);
    try {
      let body = {};
      if (file) {
        const up = await API.upload('/api/emos/upload', file, 'payload');
        setPushLog(l => [...l, `✓ Payload ${up.version} uploaded`]);
        body = { upload_token: up.upload_token };
      }
      const res = await API.post(`/api/devices/${device.device_id}/emos_update`, body);
      setEmosFile(null);
      if (emosFileRef.current) emosFileRef.current.value = '';
      _pollEmosUpdate(res.version);
    } catch(e) {
      setPushLog(l => [...l, `Error: ${e.error || 'emOS update failed'}`]);
      setEmosBusy(false);
    }
  }

  function _pollEmosUpdate(version) {
    let last = '';
    let failures = 0;
    const poll = setInterval(async () => {
      try {
        const devices = await API.get('/api/devices');
        const d = devices.find(x => x.device_id === device.device_id);
        failures = 0;
        const stage = d?.emos_update_queued ? 'Queued behind another update' : d?.emos_update_stage;
        if (stage && stage !== last) { last = stage; setPushLog(l => [...l, stage]); }
        if (d && !d.emos_update_in_progress && !d.emos_update_queued) {
          setPushLog(l => [...l, d.emos_update_error
            ? `Error: ${d.emos_update_error}`
            : `✓ emOS ${_emosLabel(version)} running and confirmed`]);
          clearInterval(poll); setEmosBusy(false);
        }
      } catch(e) {
        // The controller being briefly unreachable is not the update failing.
        if (++failures > 20) { clearInterval(poll); setEmosBusy(false); }
      }
    }, 3000);
  }

  async function doRollback() {
    const name = device.label || device.device_id;
    if (!confirm(`Roll ${name} back to ${device.firmware_previous}?\n\nThe Echo restarts on that version and is offline for about a minute.`)) return;
    setPushing(true); setPushLog([`Rolling back to ${device.firmware_previous}…`]);
    try {
      await API.post(`/api/devices/${device.device_id}/rollback`, {});
      _pollReconnect(device.firmware_previous, device.firmware_ver);
    } catch(e) {
      setPushLog([`Error: ${e.error || 'Rollback failed'}`]);
      setPushing(false);
    }
  }

  async function doApprove() {
    if (!approveLabel.trim()) { alert('Please enter a label'); return; }
    setApproving(true);
    try {
      await API.post(`/api/devices/${device.device_id}/approve`, { label: approveLabel });
      onApprove();
      onClose();
    } catch(e) { alert(e.error || 'Approval failed'); }
    setApproving(false);
  }

  async function doRename() {
    const trimmed = renameValue.trim();
    if (!trimmed) { alert('Label cannot be empty'); return; }
    if (trimmed === device.label) { setRenaming(false); return; }
    setRenameSaving(true);
    try {
      // PATCH /api/devices/{id} — confirmed against em_api.py: requires
      // {label}, broadcasts a device_update event over /api/events that
      // App's WebSocket listener already applies to live device state,
      // so no manual setDevices() needed here.
      await API.patch(`/api/devices/${device.device_id}`, { label: trimmed });
      setRenaming(false);
    } catch(e) {
      alert(e.error || 'Rename failed');
    }
    setRenameSaving(false);
  }

  async function doDelete() {
    setDeleting(true);
    try {
      // DELETE /api/devices/{id} — confirmed against em_api.py. Broadcasts
      // device_deleted, which App's WebSocket listener already filters out
      // of device state, so closing here is enough — no manual cleanup.
      await API.del(`/api/devices/${device.device_id}`);
      onClose();
    } catch(e) {
      alert(e.error || 'Delete failed');
      setDeleting(false);
      setConfirmDelete(false);
    }
  }

  const row = (k, v, c) => (
    <div style={{ display: 'flex', justifyContent: 'space-between', padding: 'var(--space-4) 0', borderBottom: '1px solid var(--hairline)' }}>
      <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--muted)' }}>{k}</span>
      <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: c || 'var(--text)', fontWeight: 600 }}>{v}</span>
    </div>
  );

  return (
    <div style={{ position: 'fixed', inset: 0, background: 'rgba(180,176,168,0.5)', display: 'flex', alignItems: 'center', justifyContent: 'center', zIndex: 100, backdropFilter: 'blur(8px)' }}
      onClick={e => e.target === e.currentTarget && onClose()}>
      {/* Fixed height (not maxHeight): every tab renders in an identical
          frame — content scrolls inside, the window never resizes as you
          move between tabs. */}
      <div className="em-modal" style={{ width: 'min(900px,95vw)', height: 'min(700px,90vh)', background: 'linear-gradient(170deg,var(--raised),var(--surface))', border: '1px solid var(--border)', borderRadius: 'var(--radius-dialog)', boxShadow: '0 24px 80px rgba(0,0,0,0.3),0 2px 0 var(--sheen) inset', display: 'flex', flexDirection: 'column', overflow: 'hidden', animation: 'fadeIn 0.15s ease' }}>
        {/* Header */}
        <div className="em-modal-head" style={{ background: 'linear-gradient(180deg,var(--card),var(--bg))', borderBottom: '1px solid var(--border-hard)', padding: 'var(--space-10) var(--space-12) 0', boxShadow: '0 1px 0 var(--sheen) inset' }}>
          <div className="em-modal-headrow" style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-10)', marginBottom: 'var(--space-8)' }}>
            <LedRing state={state} size={72} flash={identifying}/>
            <div style={{ flex: 1, minWidth: 0 }}>
              {renaming ? (
                <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-4)' }}>
                  <input
                    type="text" value={renameValue} autoFocus maxLength={_MAX_LABEL}
                    onChange={e => setRenameValue(e.target.value)}
                    onKeyDown={e => {
                      if (e.key === 'Enter') doRename();
                      if (e.key === 'Escape') { setRenaming(false); setRenameValue(device.label || ''); }
                    }}
                    style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-2xl)', fontWeight: 600, padding: 'var(--space-2) var(--space-4)', maxWidth: 280 }}
                  />
                  <Pill small onClick={doRename} disabled={renameSaving}>{renameSaving ? 'Saving…' : 'Save'}</Pill>
                  <Pill small onClick={() => { setRenaming(false); setRenameValue(device.label || ''); }}>Cancel</Pill>
                </div>
              ) : (
                <div
                  {...(isAdmin ? asButton(() => setRenaming(true)) : {})}
                  title={isAdmin ? `${device.label || device.device_id} — click to rename` : (device.label || device.device_id)}
                  style={{
                    fontFamily: "var(--font-sans)", fontSize: 'var(--fs-2xl)', color: 'var(--text)', fontWeight: 600,
                    letterSpacing: 'var(--tracking-tight)', lineHeight: 1, cursor: isAdmin ? 'pointer' : 'default',
                    display: 'inline-block',
                  }}>
                  {device.label ? _middleEllipsis(device.label, 32) : <span style={{ color: 'var(--muted)' }}>{device.device_id.slice(0,8)}…</span>}
                </div>
              )}
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginTop: 'var(--space-2)', letterSpacing: 'var(--tracking-text)',
                            whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}
                   title={[device.firmware_ver, _kernelTitle(device)].filter(Boolean).join(' · ') || undefined}>
                {(() => {
                  const ip = device.ip && device.ip !== '127.0.0.1' ? device.ip : null;
                  const ipStr = device.connected ? (ip || '—') : (ip ? `${ip} (last seen)` : '—');
                  const os = [_osLabel(device), _kernelLabel(device)].filter(Boolean).join(' · ');
                  return <>{ipStr} · {device.device_id} · {_middleEllipsis(device.firmware_ver, 24, 7) || 'unknown'}{os && ` · ${os}`}</>;
                })()}
                {needsUpdate && <span style={{ color: 'var(--warn)', marginLeft: 'var(--space-5)' }}>Update available</span>}
              </div>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-5)' }}>
              <div className="em-on-dark" style={{ background: 'linear-gradient(160deg,var(--lcd-face),var(--lcd-deep))', border: '1px solid var(--lcd-line)', borderRadius: 'var(--radius-md)', padding: '5px 12px', boxShadow: 'inset 0 1px 3px rgba(0,0,0,0.5)' }}>
                <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: state.lcd, textShadow: `0 0 8px color-mix(in srgb, ${state.dot} 53%, transparent)`, letterSpacing: 'var(--tracking-text)' }}>{state.label.toUpperCase()}</span>
              </div>
              {isAdmin && device.approved && device.connected && !confirmDelete && (
                <span title={!device.identifyRingCapable ? 'This firmware cannot flash its ring on request'
                              : 'Flash this Echo\u2019s ring for 30 seconds so you can find it'}>
                  <Pill small disabled={identifying || !device.identifyRingCapable} onClick={doIdentify}>
                    {identifying ? 'Flashing\u2026' : 'Identify'}
                  </Pill>
                </span>
              )}
              {isAdmin && !confirmDelete && (
                <CircleButton onClick={() => setConfirmDelete(true)} title="Delete device" color="var(--error)">🗑</CircleButton>
              )}
              {isAdmin && confirmDelete && (
                <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-3)' }}>
                  <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--error)' }}>Delete?</span>
                  <Pill small danger disabled={deleting} onClick={doDelete}>{deleting ? '…' : 'Confirm'}</Pill>
                  <Pill small onClick={() => setConfirmDelete(false)} disabled={deleting}>Cancel</Pill>
                </div>
              )}
              <CircleButton onClick={onClose} title="Close">×</CircleButton>
            </div>
          </div>
          {identifyNote && (
            <div role="status" style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--warn)', marginBottom: 'var(--space-4)' }}>
              {identifyNote}
            </div>
          )}
          {/* What deleting leaves behind in Home Assistant (#375). Full width
              and under the header row, not beside Confirm: a sentence that
              fits next to a button is not read, and the port it names is the
              whole value of it. Same amber notice surface as the controller
              update banner — `em-on-dark` for the dark-theme text tokens it
              implies, `--notice-bg` for the panel. */}
          {isAdmin && confirmDelete && (
            <div className="em-on-dark" style={{ display: 'flex', alignItems: 'baseline', gap: 'var(--space-5)', marginBottom: 'var(--space-6)', padding: 'var(--space-5) var(--space-7)', background: 'var(--notice-bg)', border: '1px solid var(--notice-line)', borderRadius: 'var(--radius-lg)', fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', color: 'var(--text)', lineHeight: 1.5 }}>
              <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', color: 'var(--warn)', fontWeight: 600, flexShrink: 0 }}>Home Assistant</span>
              <span>{_deleteHaWarning(device)}</span>
            </div>
          )}
          {device.approved ? (
            <TabBar tabs={TABS} current={tab} onSelect={setTab} />
          ) : (
            // One tab is not a tab bar — it reads as a label and the approval
            // form sat behind a click. Pending devices get a banner instead.
            <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-4)', marginBottom: -1, padding: '9px 14px', background: 'linear-gradient(180deg,var(--accent-tint),var(--surface))', border: '1px solid var(--accent-line)', borderBottom: '1px solid var(--surface)', borderRadius: 'var(--radius-md) var(--radius-md) 0 0', fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', color: 'var(--accent-deep)', lineHeight: 1.4 }}>
              <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', color: 'var(--warn)', fontWeight: 600, flexShrink: 0 }}>Action required</span>
              <span>Name this device below, then approve it to add it to your fleet.</span>
            </div>
          )}
        </div>

        {/* Body */}
        {/* Focusable so a keyboard can scroll it: on the Logs tab it holds
            only text, and a scroll area with nothing focusable inside cannot
            be scrolled without a mouse (axe scrollable-region-focusable,
            UAT 2026-09-27 — a device with enough log lines to scroll). */}
        <div className="em-modal-body" tabIndex={0} role="region" aria-label={`${device.label || device.device_id} ${tab}`}
             style={{ flex: 1, overflowY: 'auto', padding: 'var(--space-12)' }}>

          {/* APPROVE */}
          {!device.approved && (
            <div style={{ maxWidth: 400 }}>
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-8)' }}>New Device — Pending Approval</div>
              {row('Serial', device.device_id)}
              {row('IP', device.ip && device.ip !== '127.0.0.1' ? device.ip : '—')}
              {row('First seen', relTime(device.first_seen))}
              <div style={{ marginTop: 'var(--space-12)', marginBottom: 'var(--space-4)' }}>
                <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: 'var(--text2)', marginBottom: 'var(--space-4)' }}>Label</div>
                <input type="text" value={approveLabel} maxLength={_MAX_LABEL} onChange={e => setApproveLabel(e.target.value)} placeholder="e.g. Kitchen" onKeyDown={e => e.key === 'Enter' && doApprove()}
                  aria-label="Label" className="em-inset em-input"/>
                <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-md)', color: 'var(--muted)', marginTop: 'var(--space-3)' }}>
                  Names the device everywhere — the dashboard, and “{approveLabel.trim() || '…'} Voice Assistant” in Home Assistant.
                </div>
              </div>
              {/* Approval is the consequential act on this screen, not a
                  formality: it admits the device to the fleet, opens a voice
                  satellite for it and starts accepting its microphone. The
                  button used to be a default-weight pill reading "Approve
                  Device", which read as an acknowledgement rather than a
                  decision — say what it does, then size it like it matters. */}
              <div style={{ marginTop: 'var(--space-12)', background: 'linear-gradient(160deg,var(--text),var(--bg))', border: '1px solid var(--border)', borderRadius: 'var(--radius-lg)', padding: 'var(--space-7) var(--space-8)' }}>
                <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', color: 'var(--text2)', lineHeight: 1.5, marginBottom: 'var(--space-7)' }}>
                  Approving adds this device to your fleet: it receives the fleet
                  configuration, gets a voice satellite Home Assistant can drive,
                  and its microphone starts streaming to the controller when woken.
                </div>
                <Pill big accent disabled={approving || !approveLabel.trim()} onClick={doApprove}>
                  {approving ? 'Approving…' : 'Approve & Add to Fleet'}
                </Pill>
                {!approveLabel.trim() && (
                  <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-md)', color: 'var(--muted)', marginTop: 'var(--space-5)' }}>
                    Enter a label above to continue.
                  </div>
                )}
              </div>
            </div>
          )}

          {/* STATUS */}
          {tab === 'status' && (() => {
            const s = device.stats || null;
            // cpuPct comes from the aggregate /proc/stat line, so it is a
            // share of ONLINE capacity — and MTK parks 3 of this SoC's 4 cores
            // when idle. The same work reads as half the percentage once a
            // second core comes up, so the core count belongs next to it or
            // the number invites the wrong conclusion.
            const cpuText  = s?.cpuPct != null
              ? `${s.cpuPct.toFixed(0)}%` + (s.coresOnline ? ` · ${s.coresOnline}/${s.coresTotal ?? '?'} cores` : '')
              : null;
            const lq = device.linkQuality;   // loss verdict + per-minute strip (em_tcp)
            const linkRow = _linkRow(device); // TLS + token, not TLS alone (#590)
            // Thermals: mtktscpu is the CPU zone, maxTempC the hottest of all
            // 11 zones (the PMIC and board sensors can run warmer). Amber past
            // 70C, red past 85C — well below this SoC's limits, because the
            // point is early warning. thermalCoreLimit below coresTotal means
            // the thermal governor is already capping capacity, which is the
            // signal that actually matters and shows up before temperature
            // looks alarming.
            const tempC    = s?.cpuTempC ?? null;
            const tempHot  = s?.maxTempC ?? null;
            const throttled = s?.thermalCoreLimit != null && s?.coresTotal != null
                              && s.thermalCoreLimit < s.coresTotal;
            const ramText  = s?.memUsedMb != null ? `${s.memUsedMb} / ${s.memTotalMb} MB` : null;
            const ramPct   = s?.memTotalMb? s.memUsedMb/s.memTotalMb*100 : null;
            const stoPct   = s?.storageTotalMb ? s.storageUsedMb/s.storageTotalMb*100 : null;
            const stoText  = s?.storageTotalMb != null
              ? `${(s.storageUsedMb/1024).toFixed(1)} / ${(s.storageTotalMb/1024).toFixed(1)} GB` : null;
            const cfgEff = effectiveConfig(globalConfig, device);
            const wwLabel = wwModelLabel(cfgEff.owwModel);
            return (
              <div style={{ minHeight:'100%', display:'flex', flexDirection:'column', gap:'var(--space-8)' }}>
                <div className="em-grid2" style={{ display:'grid', gridTemplateColumns:'1fr 1fr', gap:'var(--space-8)' }}>
                  <Panel label="Device">
                    {row('IP', (() => {
                      const ip = device.ip && device.ip !== '127.0.0.1' ? device.ip : null;
                      return device.connected ? (ip || '—') : (ip ? `${ip} (last seen)` : '—');
                    })())}
                    {row('Firmware', device.firmware_ver || '—')}
                    {row('WiFi network', s?.wifiSsid || '—')}
                    {/* Was a bare port number, which answered "which port" and
                        never the question anyone opens this panel with — is
                        Home Assistant actually on the other end of it (#349).
                        A device HA has never connected to is Online, idle and
                        completely unable to answer, and until this row said so
                        the only way to find out was to say the wake word and
                        watch nothing happen. Measured on prod: 23 wake events
                        in 14 hours that could not start a turn, with three
                        tiles reading healthy throughout.

                        The port stays, appended: it is what a stale HA config
                        entry is keyed on, so it is the first thing needed the
                        moment this row says Waiting. */}
                    {row('Voice assistant', (() => {
                      const vs = device.voiceSatellite;
                      const p  = vs?.port ?? device.esphome_port;
                      const at = p != null ? ` · port ${p}` : '';
                      if (!vs)            return 'No satellite server';
                      if (vs.haConnected) return `HA connected${at}`;
                      if (vs.listening)   return `Waiting for HA${at}`;
                      return `Port down${at}`;
                    })(), (() => {
                      const vs = device.voiceSatellite;
                      // Not-connected is amber rather than red: HA reconnects
                      // on its own from most of the ways this happens, and a
                      // row that shouts during an ordinary restart is one
                      // people learn to skip past — the #301 cry-wolf rule.
                      if (!vs)            return 'var(--error)';
                      if (vs.haConnected) return 'var(--ok)';
                      return 'var(--warn)';
                    })())}
                    {/* One row, not two. "Connected: Yes" plus "Last seen"
                        was redundant in both directions — while connected the
                        last-seen time says nothing, and while offline the
                        Yes/No says nothing the timestamp doesn't. Merging
                        them frees a row for Volume without the panel growing. */}
                    {row('Status',
                         device.connected ? 'Online' : `Offline · last seen ${relTime(device.last_seen)}`,
                         device.connected ? 'var(--ok)' : 'var(--warn)')}
                    {row('Volume', device.volume != null
                         ? `${Math.round(device.volume * 100)}%`
                         : (s?.volumePct != null ? `${s.volumePct}%` : '—'))}
                    {/* An offline Echo the controller is turning away says why,
                        in the row that describes its link rather than a new one. */}
                    {row('Link',
                         linkRow.refused
                           ? <span title="Hold the Echo's action button for 7 s, then select Approve pairing below. Delete it and approve it again only if no prompt appears.">{linkRow.label}</span>
                           : linkRow.label,
                         linkRow.color)}
                    {/* The eMMC's own wear report and how the current boot
                        started (schema v28). A watchdog or panic boot is the
                        sign of a hang nobody saw. Both are absent on firmware
                        that does not report them, and say so. */}
                    {row('Flash wear', device.health?.emmc
                           ? <span title={device.health.emmcPart || undefined}>{device.health.emmc.text}</span>
                           : '—',
                         _levelColor(device.health?.emmc?.level))}
                    {row('Last boot', device.health?.bootAt
                           ? [device.health.bootReason?.text, relTime(device.health.bootAt)].filter(Boolean).join(' · ')
                           : '—',
                         _levelColor(device.health?.bootReason?.level))}
                    {row('Config', (() => {
                      const n = (device.config_sections ?? []).length;
                      const total = Object.keys(CONFIG_SECTIONS).length;
                      return n === 0 ? 'Fleet' : `Local override (${n} of ${total})`;
                    })())}
                    {isAdmin && (device.pairRequest
                        || (device.connected && !device.linkTls && !device.pairingCapable)) && (
                      <div style={{ marginTop: 'var(--space-4)', display: 'grid', gap: 'var(--space-3)', justifyItems: 'start' }}>
                        <span style={{ fontSize: 'var(--fs-base)', color: 'var(--muted)' }}>
                          {device.pairRequest
                            ? 'Wants to pair. Approve only if you just held its button.'
                            : 'Not paired. Its firmware cannot ask, so pair it from here.'}
                        </span>
                        <Pill small accent disabled={pairing} onClick={doPair}>
                          {pairing ? 'Pairing…' : device.pairRequest ? 'Approve pairing' : 'Pair'}
                        </Pill>
                      </div>
                    )}
                  </Panel>
                  <Panel label="Resources">
                    <StatBar label="CPU"     pct={s?.cpuPct}    text={cpuText}/>
                    <StatBar label="RAM"     pct={ramPct}        text={ramText}/>
                    <StatBar label="Storage" pct={stoPct}        text={stoText}/>
                    {/* Scalar health metrics as one deliberate row rather than
                        three label/value lines stacked after the bars. Ordered
                        by how often they are the answer on this hardware: the
                        link first (the usual suspect — the RF counters are
                        useless, so RSSI and RTT are all there is), thermals
                        last because they are almost always boring, and loudly
                        when they are not. Each carries a headroom meter so the
                        row rhymes with the capacity bars above it. */}
                    <div style={{ display:'flex', gap:'var(--space-7)', marginTop:'var(--space-1)' }}>
                      {/* Band alongside RSSI, because one SSID spanning both
                          radios lets a device re-associate to the slower one
                          silently: measured on this fleet, 2.4GHz runs about
                          60 Mbps against 143 on 5GHz. A device knocked off
                          5GHz can then sit on 2.4 indefinitely with nothing
                          on screen to say so. Shown as a note rather than its
                          own tile — it qualifies the link reading, it is not
                          a separate health metric. */}
                      {/* Headline is the signal, but the GRADE (colour and
                          meter) is packet loss, not signal: VVV showed full
                          bars at -43dBm while the AP resent 66% of its frames
                          (2026-09-23). So a lossy link still goes amber or red
                          at full signal — interference or the device, not
                          distance. The dBm headlines rather than the verdict
                          word, with band and loss below, because the three
                          did not fit one line (Wil, 2026-09-27). */}
                      <StatTile
                        label="Link" value={s?.wifiRssi ?? null} unit="dBm"
                        grade={LINK_VERDICT[lq?.verdict]}
                        sev={lq?.verdict === 'poor' ? 'bad' : lq?.verdict === 'fair' ? 'warn' : 'ok'}
                        pct={lq?.lossPct == null ? null : Math.max(0, 100 - lq.lossPct * 10)}
                        glyph={<SignalBars rssi={s?.wifiRssi ?? null}/>}
                        sub={[wifiBand(s?.wifiFreqMhz),
                              lq?.lossPct != null ? `${lq.lossPct}% loss` : null]
                             .filter(Boolean).join(' · ') || null}
                      />
                      {/* Amber past 200ms, red past 1s — the same thresholds the
                          RTT instrumentation counts excursions against. */}
                      <StatTile
                        label="Latency" value={device.rttMs != null ? device.rttMs : null} unit="ms"
                        sev={device.rttMs == null ? 'ok' : device.rttMs >= 1000 ? 'bad' : device.rttMs >= 200 ? 'warn' : 'ok'}
                        pct={device.rttMs == null ? null : Math.min(100, device.rttMs / 500 * 100)}
                      />
                      {/* Scaled 20-90C so the meter shows real headroom; this
                          SoC idles ~33C. thermalCoreLimit below the core count
                          means the governor is already capping capacity, which
                          bites before any temperature looks alarming — so that
                          is the one thing in this row allowed to shout. */}
                      <StatTile
                        label="Temp" value={tempC != null ? tempC.toFixed(1) : null} unit="°C"
                        sev={tempC == null ? 'ok' : tempC >= 85 ? 'bad' : tempC >= 70 ? 'warn' : 'ok'}
                        pct={tempC == null ? null : Math.max(0, Math.min(100, (tempC - 20) / 70 * 100))}
                        note={throttled ? `throttled ${s.thermalCoreLimit}/${s.coresTotal}` : null}
                        glyph={tempHot != null && tempC != null && tempHot > tempC + 1
                          ? <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)' }}>{tempHot.toFixed(1)} max</span>
                          : null}
                      />
                    </div>
                    {lq && <LinkStrip minutes={lq.minutes}/>}
                    {!s && <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', marginTop:'var(--space-4)' }}>waiting for device stats…</div>}
                  </Panel>
                </div>
                {device.bleProxy && (() => {
                  const b  = s?.ble || null;          // device-side scanner stats
                  const bp = device.bleProxy;         // controller-side proxy state
                  const haState = bp.haSubscribed ? 'Streaming to HA'
                    : bp.haConnected ? 'HA connected (not subscribed)'
                    : bp.listening ? 'Waiting for HA' : 'Port down (device offline)';
                  return (
                    <Panel label="Bluetooth proxy">
                      <div className="em-grid2" style={{ display:'grid', gridTemplateColumns:'1fr 1fr', gap:'0 var(--space-12)' }}>
                        <div>
                          {row('Scanner', b ? (b.scanning ? 'Scanning' : 'Stopped') : '—', b?.scanning ? 'var(--ok)' : undefined)}
                          {/* The controller's count, from the same instant as
                              Forwarded to HA; the device's own counts from
                              its boot (#410). */}
                          {row('Adverts seen', bp.advertsSeen != null ? String(bp.advertsSeen) : '—')}
                          {row('Nearby devices (5 min)', b ? String(b.uniqueAddrs ?? 0) : '—')}
                          {row('BT address', b?.bdAddr || '—')}
                        </div>
                        <div>
                          {row('Home Assistant', haState, bp.haSubscribed ? 'var(--ok)' : undefined)}
                          {row('Forwarded to HA', String(bp.advertsForwarded ?? 0))}
                          {row('ESPHome port', String(bp.port))}
                          {/* Amber on any non-zero: reopening /dev/stpbt
                              re-initialises the combo radio WiFi shares, so
                              this is the first thing to check against an
                              unexplained link drop on this device. */}
                          {row('HCI errors / restarts',
                               b ? `${b.hciErrors ?? 0} / ${b.restarts ?? 0}` : '—',
                               b && ((b.hciErrors ?? 0) > 0 || (b.restarts ?? 0) > 0)
                                 ? 'var(--warn)' : undefined)}
                        </div>
                      </div>
                    </Panel>
                  );
                })()}
              </div>
            );
          })()}

          {/* ACTIVITY — voice-turn observability; its own tab (genuinely
              useful, was cramped at the bottom of Status). */}
          {tab === 'activity' && (() => {
            const cfgEff = effectiveConfig(globalConfig, device);
            const wwLabel = wwModelLabel(cfgEff.owwModel);
            return (
              <div style={{ minHeight:'100%', display:'flex', flexDirection:'column' }}>
                <Panel label={`Voice activity — ${wwLabel} @ ${wakeBar(cfgEff, wakeModels).value.toFixed(2)}`
                  + (cfgEff.owwModel2 ? ` · ${wwModelLabel(cfgEff.owwModel2)} @ ${wakeBar(cfgEff, wakeModels, 1).value.toFixed(2)}` : '')} style={{ flex:1 }}>
                  <TurnObservability
                    turns={turns}
                    deviceId={device.device_id}
                    deviceLabel={device.label}
                    recordingsOn={cfgEff.saveUtterances}
                    nearMisses={device.owwNearMisses}
                    stateLabel={state.label.toUpperCase()}
                    stateColor={state.lcd}
                    isAdmin={isAdmin}
                    keep={cfgEff.wakeClipKeep}
                  />
                </Panel>
              </div>
            );
          })()}

          {/* CONFIG */}
          {tab === 'config' && (
            <div>
              {/* Network (WiFi) — always per-device, kept above and visually
                  separate from the fleet-inheritable config below. */}
              <div style={{ paddingBottom: 'var(--space-12)', marginBottom: 'var(--space-12)', borderBottom: '1px solid var(--line, var(--track))' }}>
                <ConnectivityTab device={device} row={row} isAdmin={isAdmin}/>
              </div>

              {/* Scoping summary. Each section below carries its own
                  Fleet/Device switch — this is just the roll-up plus a way
                  back to fully inheriting. */}
              {isAdmin && configReady && (
                <div style={{
                  display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 'var(--space-6)',
                  background: sections.length ? 'rgba(40,96,64,0.08)' : 'rgba(64,88,120,0.08)',
                  border: `1px solid ${sections.length ? 'rgba(40,96,64,0.2)' : 'rgba(64,88,120,0.2)'}`,
                  borderRadius: 'var(--radius-lg)', padding: 'var(--space-6) var(--space-8)', marginBottom: 'var(--space-12)', flexWrap: 'wrap',
                }}>
                  <div>
                    <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: 'var(--text2)' }}>
                      {sections.length
                        ? `Local override (${sections.length} of ${Object.keys(CONFIG_SECTIONS).length})`
                        : 'Following fleet config'}
                    </div>
                    <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginTop: 'var(--space-2)' }}>
                      {sections.length
                        ? `Overriding: ${sections.map(s => SECTION_LABELS[s] || s).join(', ')} — everything else tracks the fleet`
                        : 'Switch any section below to Device to customise just that part'}
                    </div>
                  </div>
                  {sections.length > 0 && (
                    <Pill onClick={() => { setSections([]); setDirty(true); }}>
                      Revert all to fleet
                    </Pill>
                  )}
                </div>
              )}

              {/* Config form — each stage editable only when scoped to Device */}
              {!configReady && (
                <div style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)' }}>Loading settings…</div>
              )}
              {configReady && <DeviceConfigForm
                config={config}
                onChange={(k, v) => setConf(k, v)}
                disabled={!isAdmin}
                sections={sections}
                shadowCapable={!device.connected || !!device.owwShadowCapable}
                triggerCapable={!device.connected || !!device.owwTriggerCapable}
                localCapable={!device.connected || !!device.owwLocalCapable}
                listen={device.connected ? device.listen : null}
                wakeCueCapable={!device.connected || !!device.wakeCueCapable}
                wakeWord2Capable={!device.connected || !!device.wakeWord2Capable}
                volumeCueCapable={!device.connected || !!device.volumeCueCapable}
                remoteVolumeArcCapable={!device.connected || !!device.remoteVolumeArcCapable}
                responseLevelCapable={!device.connected || !!device.responseLevelCapable}
                stockSoundCapable={device.connected && !!device.stockSoundCapable}
                wakeMicCapable={!device.connected || !!device.wakeMicCapable}
                sendspinCapable={!device.connected || !!device.sendspinCapable}
                sendspinPanel={device.connected && device.sendspinCapable
                  ? <SendspinPairing deviceId={device.device_id} status={device.sendspin} isAdmin={isAdmin}/>
                  : null}
                bleConnectCapable={!device.connected || !!device.bleConnectCapable}
                blePanel={device.connected && device.bleConnectCapable
                  ? <BleProxyKey deviceId={device.device_id} status={device.bleProxy} isAdmin={isAdmin}/>
                  : null}
                sshPanel={device.sshCapable
                  ? <SshAccess deviceId={device.device_id} status={device.ssh}
                      own={device.config || {}} isAdmin={isAdmin}/>
                  : null}
                mixCapable={!device.connected || !!device.audioMixCapable}
                holdCapable={!device.connected || !!device.buttonHoldCapable}
                hwEchoRef={device.connected && device.aecRef === 'hw'}
                hwRefCapable={!device.connected || !!device.aecHwRefCapable}
                onScopeChange={(id, local) => {
                  setSections(prev => local
                    ? [...prev, id]
                    : prev.filter(s => s !== id));
                  setDirty(true);
                }}
              />}

              {isAdmin && dirty && (
                <div style={{ display: 'flex', gap: 'var(--space-5)', marginTop: 'var(--space-12)' }}>
                  <Pill accent disabled={saving} onClick={pushConfig}>
                    {saving ? 'Pushing…' : 'Push config'}
                  </Pill>
                  <Pill onClick={() => {
                    setConfig(effectiveConfig(globalConfig, device));
                    setSections(device.config_sections ?? []);
                    setDirty(false);
                  }}>Cancel</Pill>
                </div>
              )}
            </div>
          )}

          {/* CONSOLE — fills the whole tab frame */}
          {tab === 'console' && (
            device.connected
              ? <div style={{ height: '100%' }}><Shell deviceId={device.device_id} token={token} height="100%"/></div>
              : <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--warn)' }}>Device offline — console unavailable</div>
          )}

          {/* UPDATES */}
          {tab === 'updates' && (
            <div style={{ minHeight:'100%', display:'flex', flexDirection:'column', gap:'var(--space-8)' }}>

              {/* Firmware state */}
              <Panel label="Firmware">
                <div style={{ display:'flex', alignItems:'flex-end', justifyContent:'space-between', gap:'var(--space-8)', flexWrap:'wrap' }}>
                  <div style={{ display:'flex', gap:'var(--space-8)', alignItems:'flex-end', flexWrap:'wrap', minWidth:0 }}>
                    <Lcd label="On device"  value={device.firmware_ver || '—'} maxChars={16} color={needsUpdate ? 'var(--lcd-amber)' : 'var(--lcd-green)'}/>
                    <Lcd label="Available"  value={release?.version || '—'} maxChars={16} color="var(--lcd-dim)"/>
                    {device.firmware_previous && (
                      <Lcd label="Rollback slot" value={device.firmware_previous} maxChars={16} color="var(--lcd-dim)"/>
                    )}
                  </div>
                  <div style={{ display:'flex', alignItems:'center', gap:'var(--space-6)' }}>
                    <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color: needsUpdate ? 'var(--warn)' : 'var(--ok)' }}>
                      {release?.version ? (needsUpdate ? `Update ${release.version} available` : 'Up to date') : 'No release info'}
                    </span>
                    {/* #159: with the background poll off, "No release info"
                        and a GitHub outage look identical from here — and
                        this tab is where someone comes to find out, so the
                        blank has to name its own cause or it reads as a
                        fault. Shown whatever the release state, because the
                        stale-by-design case ("Up to date", last checked in
                        March) is the one that misleads hardest. Inline
                        rather than a site-wide banner: it is a setting
                        somebody chose on purpose, and a persistent warning
                        for a deliberate choice trains people to ignore
                        warnings. */}
                    {!autoChecks && (
                      <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--lcd-dim)' }}
                            title="update_check_interval is 0 — the controller makes no background connection to GitHub. Check now still works.">
                        Auto-checks off
                      </span>
                    )}
                    <Pill small onClick={doCheckRelease} disabled={checkingRelease}>
                      {checkingRelease ? 'Checking…' : 'Check now'}
                    </Pill>
                  </div>
                </div>
                {/* Action bar, directly under the version it acts on.
                    "Push update" used to live in its own panel BELOW this one,
                    so reaching the button people come to this tab to press
                    meant scrolling past everything else — and putting release
                    notes above it made that worse. Reads top to bottom as
                    state, then act, then detail. */}
                <div style={{ display:'flex', alignItems:'center', gap:'var(--space-5)', flexWrap:'wrap', marginTop:'var(--space-8)' }}>
                  <Pill accent={device.connected && !pushing && needsUpdate}
                        disabled={!device.connected || pushing || emosBusy || !needsUpdate}
                        onClick={doUpdate}>
                    {pushing && !localFile ? 'Updating…'
                      : needsUpdate ? `Update to ${release?.version || 'latest'}` : 'Up to date'}
                  </Pill>
                  {needsUpdate && !device.connected && (
                    <span style={{ fontSize:'var(--fs-sm)', color:'var(--warn)' }}>Echo offline — connect it to update.</span>
                  )}
                  {device.firmware_previous && (
                    <Pill disabled={!device.connected || pushing} onClick={doRollback}>
                      Roll back to {device.firmware_previous}
                    </Pill>
                  )}
                  <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', lineHeight:1.5, flex:'1 1 220px', minWidth:0 }}>
                    A/B slots — the previous binary stays available, and the device
                    rolls itself back if an update fails to start.
                  </span>
                </div>

                {/* Release notes, collapsed to one line: a click from the
                    decision, never in front of the action. Same disclosure
                    idiom as the Advanced sections.

                    Preformatted rather than rendered markdown on purpose —
                    React and xterm are the only vendored libraries, and adding
                    a markdown renderer to style a release note is a poor
                    trade. Simply-written notes read fine as text, and the
                    GitHub link covers the rest. */}
                {needsUpdate && release?.notes && (
                  <div style={{ marginTop:'var(--space-7)', borderTop:'1px solid var(--hairline)', paddingTop:'var(--space-5)' }}>
                    <div {...asButton(() => setNotesOpen(o => !o), { expanded: notesOpen })} style={{
                      fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                      textTransform:'uppercase', letterSpacing:'var(--tracking-heading)', cursor:'pointer',
                      userSelect:'none', display:'flex', alignItems:'center', gap:'var(--space-3)',
                    }}>
                      <span>{notesOpen ? '▾' : '▸'}</span>
                      What&apos;s in {release.version}
                      {release.published_at && (
                        <span style={{ marginLeft:'auto', letterSpacing:0, textTransform:'none' }}>
                          {new Date(release.published_at).toLocaleDateString()}
                        </span>
                      )}
                    </div>
                    {notesOpen && (
                      <>
                        <pre style={{
                          fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', lineHeight:1.65,
                          color:'var(--text2)', whiteSpace:'pre-wrap', wordBreak:'break-word',
                          margin:'var(--space-6) 0 0', maxHeight:320, overflowY:'auto',
                        }}>{release.notes}</pre>
                        {release.release_url && (
                          <a href={release.release_url} target="_blank" rel="noreferrer"
                             style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                                      display:'inline-block', marginTop:'var(--space-4)' }}>
                            View release on GitHub →
                          </a>
                        )}
                      </>
                    )}
                  </div>
                )}
              </Panel>

              {/* emOS (#573). Its own panel because it updates
                  independently of the firmware: different release, different
                  thing written, different way back. Only on a device that has
                  said it runs emOS. */}
              {device.baseOs === 'emos' && (() => {
                const busy = emosBusy || device.emos_update_in_progress || device.emos_update_queued;
                const avail = !!device.emosUpdateAvailable;
                return (
                <Panel label="emOS">
                  <div style={{ display:'flex', alignItems:'flex-end', justifyContent:'space-between', gap:'var(--space-8)', flexWrap:'wrap' }}>
                    <div style={{ display:'flex', gap:'var(--space-8)', alignItems:'flex-end', flexWrap:'wrap', minWidth:0 }}>
                      <Lcd label="On device" value={_emosLabel(device.emosVersion) || '—'} maxChars={16} color={device.emosOffer === 'current' ? 'var(--lcd-green)' : 'var(--lcd-amber)'}/>
                      <Lcd label="Available" value={_emosLabel(device.emosLatest) || '—'} maxChars={16} color="var(--lcd-dim)"/>
                    </div>
                    <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color: avail ? 'var(--warn)' : device.emosOffer === 'current' ? 'var(--ok)' : 'var(--muted)' }}>
                      {!device.emosVersion ? 'Version not read yet'
                        : !device.emosLatest ? 'No release info'
                        : avail ? `Update ${_emosLabel(device.emosLatest)} available`
                        : device.emosOffer === 'wizard' ? `${_emosLabel(device.emosLatest)} installs with the wizard`
                        : device.emosOffer === 'current' ? 'Up to date' : 'Version not recognised'}
                    </span>
                  </div>
                  <div style={{ display:'flex', alignItems:'center', gap:'var(--space-5)', flexWrap:'wrap', marginTop:'var(--space-8)' }}>
                    <Pill accent={device.connected && !busy && !pushing && avail}
                          disabled={!device.connected || busy || pushing || !avail}
                          onClick={() => doEmosUpdate(null)}>
                      {busy ? 'Updating…' : avail ? `Update to ${_emosLabel(device.emosLatest)}`
                        : device.emosOffer === 'current' ? 'Up to date' : 'No update'}
                    </Pill>
                    <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', lineHeight:1.5, flex:'1 1 220px', minWidth:0 }}>
                      Restarts the Echo. It restores the previous image by itself
                      if the new one fails. Keep it powered while it updates.
                    </span>
                  </div>
                  {/* The developer path, as Local Build is for firmware. */}
                  <div style={{ display:'flex', gap:'var(--space-5)', alignItems:'center', flexWrap:'wrap', marginTop:'var(--space-7)', borderTop:'1px solid var(--hairline)', paddingTop:'var(--space-5)' }}>
                    <input ref={emosFileRef} type="file" accept=".zip" style={{ display:'none' }}
                      onChange={e => setEmosFile(e.target.files[0] || null)}/>
                    <Pill small onClick={() => emosFileRef.current?.click()} disabled={busy}>
                      {emosFile ? '⇄ Change' : 'Local payload'}
                    </Pill>
                    {emosFile ? (
                      <>
                        <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--text2)', flex:1, overflow:'hidden', textOverflow:'ellipsis', whiteSpace:'nowrap', minWidth:0 }}>
                          {emosFile.name} · {(emosFile.size/1024).toFixed(0)} KB
                        </span>
                        <Pill small danger onClick={() => setEmosFile(null)} disabled={busy}>✕</Pill>
                        <Pill small accent disabled={!device.connected || busy || pushing} onClick={() => doEmosUpdate(emosFile)}>
                          Install
                        </Pill>
                      </>
                    ) : (
                      <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)' }}>
                        An emos-payload.zip built from emos/.
                      </span>
                    )}
                  </div>
                </Panel>
                );
              })()}

              {/* The GitHub Release panel that used to sit here held one
                  button, which now lives beside the version state above.
                  Local Build remains as the developer path — correctly
                  secondary, and no longer competing for the top half. */}
              <div className="em-grid2" style={{ display:'grid', gridTemplateColumns:'1fr', gap:'var(--space-8)' }}>
                <Panel label="Local Build">
                  <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', lineHeight:1.6, marginBottom:'var(--space-7)' }}>
                    Deploy a binary compiled on your machine (device/build/server from compile.sh).
                  </div>
                  <input ref={fileInputRef} type="file" accept="*/*" style={{ display:'none' }}
                    onChange={e => setLocalFile(e.target.files[0] || null)}/>
                  <div style={{ display:'flex', gap:'var(--space-5)', alignItems:'center', flexWrap:'wrap' }}>
                    <Pill small onClick={() => fileInputRef.current?.click()} disabled={pushing}>
                      {localFile ? '⇄ Change' : 'Choose file'}
                    </Pill>
                    {localFile && (
                      <>
                        <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--text2)', flex:1, overflow:'hidden', textOverflow:'ellipsis', whiteSpace:'nowrap', minWidth:0 }}>
                          {localFile.name} · {(localFile.size/1024).toFixed(0)} KB
                        </span>
                        <Pill small danger onClick={() => setLocalFile(null)} disabled={pushing}>✕</Pill>
                        <Pill small accent disabled={!device.connected || pushing} onClick={doLocalDeploy}>
                          {uploading ? 'Uploading…' : pushing ? 'Deploying…' : 'Deploy'}
                        </Pill>
                      </>
                    )}
                  </div>
                </Panel>
              </div>

              {/* Maintenance — device-side payloads that are not the firmware
                  binary. These used to sit on the Status tab beside Secure
                  link, which was the wrong home: Status describes what a device
                  IS, and re-applying a payload is something you DO. It belongs
                  next to deploy and rollback. */}
              {isAdmin && (
                <Panel label="Maintenance">
                  <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', lineHeight:1.6, marginBottom:'var(--space-7)' }}>
                    Re-apply the debloat payloads: sync the boot script and hide any
                    Amazon package added to the list since this device was provisioned.
                    Runs automatically with every firmware update — this is for a device
                    already on the current firmware, which the automatic path never
                    reaches. Idempotent, and newly hidden packages stop at the next
                    device restart.
                  </div>
                  {/* Disabled WITH THE REASON on a device that is not running
                      Android, rather than offered as a control that quietly
                      achieves nothing. The payload is a package list and a
                      Magisk boot script; on a device with neither, the write
                      lands nowhere, the confirmation never comes, and the
                      transfer holds that device's shell lock until it times
                      out. `androidUserspace` is the server's own answer, not
                      a rule re-derived here — the endpoint refuses on the
                      same value. */}
                  <Pill small disabled={!device.connected || debloating || device.androidUserspace === false}
                        onClick={doDebloat}>
                    {debloating ? 'Applying…' : 'Re-apply debloat'}
                  </Pill>
                  {device.androidUserspace === false && (
                    <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', marginTop:'var(--space-5)' }}>
                      Not available — this device is not running Android, so there is nothing to debloat.
                    </div>
                  )}
                </Panel>
              )}


              {/* On-device wake word assets.

                  Separate from firmware on purpose: the runtime is 12.3MB and
                  changes far less often than the binary, so it is not in the
                  OTA payload. That makes it invisible unless something says
                  so — a device can be configured for on-device scoring and
                  silently not be doing it, which is the failure this panel
                  exists to make legible. */}
              {isAdmin && device.owwShadowCapable && (
                <Panel label="On-device wake word">
                  <div style={{ display:'flex', alignItems:'center', gap:'var(--space-6)', flexWrap:'wrap', marginBottom:'var(--space-6)' }}>
                    <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)',
                      color: !assets ? 'var(--muted)'
                           : assets.status === 'installed' ? 'var(--ok)'
                           : assets.status === 'blocked' ? 'var(--error)'
                           : assets.status === 'unknown' ? 'var(--muted)'
                           : 'var(--warn)' }}>
                      {!assets ? 'checking…'
                        : assets.status === 'installed' ? 'Installed'
                        : assets.status === 'outdated' ? 'Out of date'
                        : assets.status === 'blocked' ? 'Not enough space'
                        : assets.status === 'unknown' ? 'Device offline — state unknown'
                        : 'Not installed'}
                    </span>
                    {assets?.free_mb != null && (
                      <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)' }}>
                        {assets.free_mb}MB free
                      </span>
                    )}
                  </div>
                  <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', lineHeight:1.6, marginBottom:'var(--space-7)' }}>
                    The ONNX runtime and wake models the device needs to score
                    locally (~15MB). They are not part of the firmware, so they
                    install separately and survive updates. Scoring only starts
                    after a device restart.
                  </div>
                  {assets?.blocked && (
                    <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--error)', marginBottom:'var(--space-6)' }}>
                      {assets.blocked}
                    </div>
                  )}
                  {(assets?.problems || []).map((p, i) => (
                    <div key={i} style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--warn)', marginBottom:'var(--space-4)' }}>
                      {p}
                    </div>
                  ))}
                  <Pill small
                        disabled={!device.connected || installing || assets?.status === 'installed'}
                        onClick={doInstallAssets}>
                    {installing ? 'Installing…'
                      : assets?.status === 'installed' ? 'Installed'
                      : assets?.status === 'outdated' ? 'Update assets'
                      : 'Install assets'}
                  </Pill>
                  {!installing && assets?.missing?.length > 0 && (
                    <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', marginLeft:'var(--space-5)' }}>
                      {assets.missing.length} file(s) to send
                    </span>
                  )}

                  {/* Progress. Determinate whenever the GET told us what is
                      missing; indeterminate only in the brief window before
                      the first file is announced. */}
                  {installing && (() => {
                    const sizes = Object.fromEntries((assets?.required || []).map(a => [a.name, a.size]));
                    const total = (assets?.missing || []).reduce((n, nm) => n + (sizes[nm] || 0), 0);
                    const pct   = total > 0 ? Math.min(100, Math.round(assetSent / total * 100)) : 0;
                    return (
                      <div style={{ marginTop: 'var(--space-7)' }}>
                        <div style={{ display:'flex', justifyContent:'space-between', alignItems:'baseline', marginBottom:'var(--space-3)' }}>
                          <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--text2)' }}>
                            {assetNow ? `Sending ${assetNow}…` : 'Working…'}
                          </span>
                          {total > 0 && (
                            <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)' }}>
                              {(assetSent/1024/1024).toFixed(1)} / {(total/1024/1024).toFixed(1)} MB
                            </span>
                          )}
                        </div>
                        <div style={{ height:6, borderRadius:3, background:'var(--lcd-bg)', border:'1px solid var(--lcd-line)', overflow:'hidden', boxShadow:'inset 0 1px 3px rgba(0,0,0,0.5)' }}>
                          {/* No size known yet — fill it dimly rather than
                              animate, which would need a keyframe this
                              stylesheet does not have and would overstate
                              how much the bar knows. */}
                          <div style={{ height:'100%', width:`${total > 0 ? pct : 100}%`,
                                        background: total > 0 ? 'linear-gradient(90deg,var(--accent-hi),var(--accent-lit))' : 'var(--accent-deep)',
                                        transition:'width 0.3s ease' }}/>
                        </div>
                      </div>
                    );
                  })()}

                  {/* The controller's own narration, in place of an alert().
                      Kept after the run so a failure can be read, not just
                      acknowledged and lost. */}
                  {assetLog.length > 0 && (
                    <div style={{ marginTop:'var(--space-6)', maxHeight:120, overflowY:'auto', background:'var(--lcd-bg)', border:'1px solid var(--lcd-line)', borderRadius:'var(--radius-md)', padding:'var(--space-4) var(--space-5)', boxShadow:'inset 0 2px 4px rgba(0,0,0,0.5)' }}>
                      {assetLog.map((l, i) => (
                        <div key={i} style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', lineHeight:1.6,
                          color: l.level === 'error' ? 'var(--error)' : l.level === 'warn' ? 'var(--warn)' : 'var(--lcd-green)' }}>
                          {l.text}
                        </div>
                      ))}
                    </div>
                  )}

                  {assetResult && (
                    <div style={{ marginTop:'var(--space-6)', display:'flex', gap:'var(--space-4)', alignItems:'flex-start',
                                  border:`1px solid ${assetResult.ok ? 'var(--ok)' : 'var(--error)'}`,
                                  background: assetResult.ok ? 'rgba(40,96,64,0.10)' : 'rgba(154,48,32,0.10)',
                                  borderRadius:'var(--radius-md)', padding:'var(--space-5) var(--space-6)' }}>
                      <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-base)', color: assetResult.ok ? 'var(--ok)' : 'var(--error)' }}>
                        {assetResult.ok ? '●' : '✕'}
                      </span>
                      <span style={{ fontFamily:"var(--font-sans)", fontSize:'var(--fs-base)', color:'var(--text2)', lineHeight:1.5 }}>
                        {assetResult.text}
                      </span>
                    </div>
                  )}
                </Panel>
              )}

              {/* Activity console — always present so the layout never jumps
                  when a deploy starts */}
              <div className="em-inset" style={{ '--em-inset-pad':'14px', fontFamily:"var(--font-mono)", fontSize:'var(--fs-base)', minHeight:96, flex:1 }}>
                {pushLog.length === 0 && !pushing && (
                  <span style={{ color:'var(--lcd-dim)' }}>— no deploy activity this session —</span>
                )}
                {pushLog.map((line, i) => (
                  <div key={i} style={{
                    color: line.startsWith('✓') ? 'var(--lcd-green)'
                         : line.startsWith('⚠') ? 'var(--warn)'
                         : line.startsWith('Error') ? 'var(--error)'
                         : 'var(--lcd-faint)',
                    marginBottom:'var(--space-2)',
                    textShadow: line.startsWith('✓') ? '0 0 8px rgba(140,200,100,0.4)' : 'none',
                  }}>{line}</div>
                ))}
                {(pushing || emosBusy) && <span style={{ color:'var(--lcd-dim)' }}>▌</span>}
              </div>
            </div>
          )}

          {/* LOGS */}
          {tab === 'logs' && (
            <div>
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-8)' }}>Device and controller logs</div>
              {logsLoading ? (
                <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--muted)' }}>Loading…</div>
              ) : logs.length === 0 ? (
                <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--muted)' }}>No logs</div>
              ) : logs.map((entry, i) => (
                <div key={i} style={{ display: 'flex', gap: 'var(--space-6)', alignItems: 'baseline', padding: 'var(--space-4) 0', borderBottom: '1px solid var(--hairline)' }}>
                  {/* Two-digit hour and a width in ch: the column is monospaced, and
                      "9:05:01 am" is a character shorter than "11:37:57 am", which
                      misaligned every row before ten o'clock. */}
                  <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--faint)', minWidth: '11ch', whiteSpace: 'nowrap', flexShrink: 0 }}>{new Date(entry.ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })}</span>
                  <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: eventAccent(entry.level), textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', minWidth: 48, flexShrink: 0 }}>{entry.level}</span>
                  <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: entry.source === 'device' ? 'var(--lcd-dim)' : 'var(--accent-deep)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)', minWidth: 64, flexShrink: 0 }}>{entry.source}</span>
                  <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: 'var(--text2)' }}>{entry.message}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

// ─── Device card ──────────────────────────────────────────────────────────────

function Card({ device, onClick }) {
  const state = deviceState(device);
  const isPending = !device.approved;

  return (
    <div {...asButton(onClick)} style={{ background: 'linear-gradient(160deg,var(--card),var(--bg))', border: '1px solid var(--border)', borderRadius: 'var(--radius-card)', cursor: 'pointer', boxShadow: '0 4px 16px var(--track),0 1px 0 var(--sheen) inset', transition: 'box-shadow 0.15s,transform 0.1s', userSelect: 'none' }}
      onMouseEnter={e => { e.currentTarget.style.boxShadow = '0 8px 28px rgba(0,0,0,0.18),0 1px 0 var(--sheen) inset'; e.currentTarget.style.transform = 'translateY(-1px)'; }}
      onMouseLeave={e => { e.currentTarget.style.boxShadow = '0 4px 16px var(--track),0 1px 0 var(--sheen) inset'; e.currentTarget.style.transform = 'translateY(0)'; }}>
      <div style={{ background: 'linear-gradient(180deg,var(--sunken),var(--sunken))', borderBottom: '1px solid var(--border-hard)', borderRadius: 'calc(var(--radius-card) - 1px) calc(var(--radius-card) - 1px) 0 0', padding: 'var(--space-5) var(--space-8)', display: 'flex', justifyContent: 'space-between', alignItems: 'center', boxShadow: '0 1px 0 var(--sheen) inset' }}>
        {/* The NAME owns the header row; firmware · OS sits beneath it. Side by
            side, a long version squeezed the name down to two letters — and
            the name is what someone scans the grid for. */}
        <div style={{ minWidth: 0, flex: '1 1 auto' }}>
          <div title={device.label || device.device_id}
            style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-lg)', color: 'var(--text)', fontWeight: 600, letterSpacing: 'var(--tracking-tight)', ..._ROW_TEXT, display: 'block' }}>
            {device.label ? _middleEllipsis(device.label, 30) : <span style={{ color: 'var(--muted)', fontSize: 'var(--fs-base)' }}>{device.device_id.slice(0, 8)}…</span>}
          </div>
          {(device.firmware_ver || device.baseOs) && (
            <div title={[device.firmware_ver, _baseOsLabel(device.baseOs), _kernelTitle(device)].filter(Boolean).join(' · ')}
              style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)', marginTop: 'var(--space-2)', display: 'flex', minWidth: 0 }}>
              {/* The tile is narrow: "emOS (64-bit)", and nothing extra for
                  FireOS. The OS never shrinks; the firmware version gives way
                  to it, since the tooltip and the header both carry it whole. */}
              {device.firmware_ver && <span style={{ ..._ROW_TEXT, flex: '0 1 auto' }}>{_middleEllipsis(device.firmware_ver, 24, 7)}</span>}
              {_osLabel(device) && <span style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>{device.firmware_ver ? '\u00a0· ' : ''}{_osLabel(device)}</span>}
            </div>
          )}
        </div>
        {(isPending || device.pairRequest) && (
          // Chrome sized this box off the DM Mono line box rather than the
          // glyphs, so 1px symmetric padding rendered visibly bottom-heavy
          // next to the 14px label. inline-flex + lineHeight:1 makes the
          // height the text's own; the trimmed paddingRight cancels the
          // trailing letter-space Chrome leaves after the final N, which is
          // what made the word look shunted left inside its own badge.
          <div className="em-on-dark" style={{ display: 'inline-flex', alignItems: 'center', flexShrink: 0, marginLeft: 'var(--space-4)', background: 'linear-gradient(160deg,var(--lcd-face),var(--lcd-deep))', border: '1px solid var(--lcd-line)', borderRadius: 'var(--radius-sm)', padding: 'var(--space-2) var(--space-3)', paddingRight: 'calc(var(--space-3) - 0.1em)', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', lineHeight: 1, color: 'var(--accent-lit)', letterSpacing: 'var(--tracking-label)' }}>{isPending ? 'PENDING' : 'PAIRING'}</div>
        )}
      </div>
      <div style={{ display: 'flex', justifyContent: 'center', padding: 'var(--space-10) 0 var(--space-6)' }}>
        <LedRing state={state} size={120}/>
      </div>
      <div style={{ padding: '0 var(--space-8) var(--space-8)' }}>
        {/* At the 190px minimum card width a long state (OFFLINE, LISTENING)
            and a full IP do not fit on one line, and wrapping only when they
            collide left cards in one row with footers of different heights.
            So the IP always has its own line. */}
        <div className="em-inset" style={{ '--em-inset-radius':'var(--radius-md)', '--em-inset-pad':'var(--space-4) var(--space-6)', display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 'var(--space-2)' }}>
          <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: state.lcd, letterSpacing: 'var(--tracking-label)', textShadow: `0 0 8px color-mix(in srgb, ${state.dot} 53%, transparent)`, whiteSpace: 'nowrap' }}>{state.label.toUpperCase()}</span>
          {(() => {
            const ip = device.ip && device.ip !== '127.0.0.1' ? device.ip : null;
            return (
              <span title={!device.connected && ip ? 'Last known address' : undefined}
                    style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--lcd-dim)', letterSpacing: 'var(--tracking-label)', whiteSpace: 'nowrap' }}>{ip || '—'}</span>
            );
          })()}
        </div>
      </div>
    </div>
  );
}

// ─── Provisioning Wizard ──────────────────────────────────────────────────────

// ADB-over-WebUSB client — thin wrapper around @yume-chan/adb 2.1.0.
// Lazy-loads from esm.sh on first use (dynamic import works in classic scripts).
// Exposes the same interface the wizard step runners expect:
//   Client.requestDevice() -> client
//   client.connect()
//   client.shell(cmd)   -> string
//   client.push(path, Uint8Array, onProgress?)
//   client.pull(path)   -> Uint8Array
//   client.close()
const ADB_AUTH_TIMEOUT_MS = 20000;

const _ADB = (() => {
  // Module cache — loaded once on first requestDevice() call.
  let _mods = null;

  async function _load(logFn) {
    if (_mods) return _mods;
    logFn('Loading ADB library from esm.sh…');
    // Every module pins @yume-chan/adb to 2.1.0: credential-web declares
    // ^2.1.0, and an unpinned bundle pulls 2.6.x beside ours (#1206, where a
    // mixed copy broke the RSA key path).
    const [webUsbMod, adbMod, credMod] = await Promise.all([
      import('https://esm.sh/@yume-chan/adb-daemon-webusb@2.1.0?bundle&deps=@yume-chan/adb@2.1.0'),
      import('https://esm.sh/@yume-chan/adb@2.1.0?bundle'),
      import('https://esm.sh/@yume-chan/adb-credential-web@2.1.0?bundle&deps=@yume-chan/adb@2.1.0'),
    ]);
    _mods = {
      manager:       webUsbMod.AdbDaemonWebUsbDeviceManager,
      Transport:     adbMod.AdbDaemonTransport,
      Adb:           adbMod.Adb,
      defaultAuths:  adbMod.ADB_DEFAULT_AUTHENTICATORS,
      // The browser's ADB key, kept in IndexedDB so it is the same key on
      // every visit. adb 2.1.0 requires a store: without one, any adbd that
      // asks for a key (FireOS with ro.adb.secure=1) crashed the step on
      // credentialStore.iterateKeys(). TWRP never asks, which hid it.
      credentialStore: new credMod.default('EchoMuse'),
    };
    logFn('ADB library loaded.');
    return _mods;
  }

  // Drain a WHATWG ReadableStream<Uint8Array> into a single Uint8Array.
  async function _readAll(stream) {
    const reader = stream.getReader();
    const chunks = [];
    let total = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      total += value.length;
    }
    const out = new Uint8Array(total);
    let off = 0;
    for (const c of chunks) { out.set(c, off); off += c.length; }
    return out;
  }

  // Track the last usbDevice so we can release it before reconnecting.
  let _lastUsbDevice = null;

  class Client {
    constructor(adb, transport, banner, serial) {
      this._adb = adb;
      this._transport = transport;
      this.banner = banner;  // product name string, e.g. "omni_biscuit" or "csm_biscuit"
      // Carried so a WebUSB 'disconnect' event can be matched to this client
      // rather than to any other USB device the operator happens to unplug.
      this.serial = serial ?? null;
      this._log = () => {};
    }

    // Spawn a command and return its stdout as a trimmed string.
    // Must use noneProtocol — shellProtocol requires Android 7+.
    async shell(cmd) {
      const proc = await this._adb.subprocess.noneProtocol.spawn(cmd);
      const out = await _readAll(proc.output);
      return new TextDecoder().decode(out).replace(/\r\n/g, '\n').trim();
    }

    // Push bytes to a remote path via `cat >`.
    // stdin is a WritableStream<Uint8Array>; we write in 64 KB chunks.
    async push(remotePath, data, onProgress) {
      const bytes = data instanceof Uint8Array ? data : new Uint8Array(data);
      // The per-phase lines exist to localise a stall — which phase it hung in
      // is the whole diagnostic — but they are four lines per push, and a
      // provision makes eight sub-megabyte pushes that complete instantly.
      // Narrate the transfers that can actually stall; one line for the rest.
      const chatty = bytes.length >= 1024 * 1024;
      if (chatty) this._log(`push: opening cat > '${remotePath}' (${(bytes.length/1024/1024).toFixed(1)} MB)`);
      const proc  = await this._adb.subprocess.noneProtocol.spawn(`cat > '${remotePath}'`);
      if (chatty) this._log('push: stream open, writing chunks…');
      const writer = proc.stdin.getWriter();
      const SZ = 64 * 1024;
      for (let i = 0; i < bytes.length; i += SZ) {
        await writer.write(bytes.subarray(i, Math.min(i + SZ, bytes.length)));
        onProgress?.((i + SZ) / bytes.length);
      }
      if (chatty) this._log('push: all chunks written, closing stdin…');
      await writer.close();
      onProgress?.(1);
      this._log(chatty ? 'push: done.'
                       : `push: '${remotePath}' (${(bytes.length/1024).toFixed(0)} KB) done.`);
      // No drain — busybox cat on TWRP does not close stdout when stdin closes,
      // so _readAll would hang forever. The next shell command provides sequencing.
    }

    // Pull a remote file as a Uint8Array via `cat`.
    async pull(remotePath) {
      this._log(`pull: cat '${remotePath}'`);
      const proc = await this._adb.subprocess.noneProtocol.spawn(`cat '${remotePath}'`);
      this._log('pull: draining output…');
      const out = await _readAll(proc.output);
      this._log(`pull: done (${(out.length/1024/1024).toFixed(1)} MB)`);
      return out;
    }

    // Bounded: the transport's close can wait forever. On a donut in TWRP
    // 3.7.0_9-0 (41C8, 2026-11-15) step 1's duplicate-serial path awaited it
    // before showing its choice, and the step hung with nothing in the log.
    // Every caller is closing in order to throw or to move on, so giving up
    // after a few seconds costs nothing: the next requestDevice() resets the
    // WebUSB interface either way.
    async close() {
      let t;
      await Promise.race([
        this._transport.close().catch(() => {}),
        new Promise(r => { t = setTimeout(r, 3000); }),
      ]);
      clearTimeout(t);
    }

    // ── Static factory ──────────────────────────────────────────────────────

    // Open the browser USB picker, load the library, authenticate, return a
    // ready Client.  logFn is optional — wizard passes addLog.
    static async requestDevice(logFn = () => {}) {
      const blocked = webUsbBlocked();
      if (blocked) throw new Error(`${blocked.why} ${blocked.fix}`);

      const { manager, Transport, Adb, defaultAuths, credentialStore } = await _load(logFn);

      // Release any previous connection — calling connect() on an already-claimed
      // interface hangs indefinitely. This happens on retry after a reboot.
      if (_lastUsbDevice) {
        try { await _lastUsbDevice.disconnect(); } catch {}
        _lastUsbDevice = null;
      }

      logFn('Requesting USB device — select the Echo from the picker…');
      const usbDevice = await manager.BROWSER.requestDevice();
      if (!usbDevice) throw new Error('No device selected.');
      logFn(`Device selected: ${usbDevice.name ?? usbDevice.serial ?? 'unknown'}`);
      _lastUsbDevice = usbDevice;

      logFn('Opening USB connection…');
      let connection;
      try {
        connection = await usbDevice.connect();
      } catch (e) {
        const hint = usbClaimHint(e);
        if (hint) throw new Error(hint);
        throw e;
      }

      logFn('Authenticating ADB…');
      // An adbd that does not know this browser's key waits forever: the Echo
      // has no screen to accept it. firebreak (since 2026-11-11) locks rooted
      // FireOS to the key of the computer that unlocked it, so this is the
      // normal case on Android. TWRP accepts any key, and the emOS flow needs
      // nothing else.
      let authTimer;
      const transport = await Promise.race([
        Transport.authenticate({
          serial:         usbDevice.serial ?? 'echomuse',
          connection,
          credentialStore,
          authenticators: defaultAuths,
        }),
        new Promise((_, reject) => {
          authTimer = setTimeout(() => reject(new Error(
            'The Echo did not accept this browser’s ADB key. Start it in TWRP (`firebreak twrp`) and connect again.'
          )), ADB_AUTH_TIMEOUT_MS);
        }),
      ]).finally(() => clearTimeout(authTimer));
      logFn('ADB authenticated.');

      const adb = new Adb(transport);
      const banner = adb.banner?.product ?? '(unknown)';
      logFn(`Connected. Banner: ${banner}`);

      return new Client(adb, transport, banner, usbDevice.serial ?? null);
    }
  }

  return { Client };
})();

// ── AddDeviceTile ──

// asButton — props that make a clickable card or tile operable as a button:
// focusable, announced as a button, activated by Enter or Space. For
// elements holding block content, which HTML does not allow inside <button>.
// `pressed` marks the chosen one of a set, `expanded` a disclosure's state.
// Keys pressed on a nested control are left to that control.
function asButton(onActivate, { pressed, expanded, disabled } = {}) {
  return {
    role: 'button',
    tabIndex: disabled ? -1 : 0,
    'aria-pressed': pressed,
    'aria-expanded': expanded,
    'aria-disabled': disabled || undefined,
    onClick: onActivate,
    onKeyDown: e => {
      if (e.target !== e.currentTarget || (e.key !== 'Enter' && e.key !== ' ')) return;
      e.preventDefault();
      onActivate(e);
    },
  };
}

// TabBar — the raised folder tabs of the device view and Settings. Its look
// is .em-tab in dashboard.html, so both strips change together.
function TabBar({ tabs, current, onSelect, label = t => t }) {
  return (
    <div className="em-tabs">
      {tabs.map(t => (
        <button key={t} onClick={() => onSelect(t)}
          className={t === current ? 'em-tab em-tab--active' : 'em-tab'}>{label(t)}</button>
      ))}
    </div>
  );
}

function AddDeviceTile({ onClick }) {
  const [hover, setHover] = useState(false);
  return (
    <div
      {...asButton(onClick)} aria-label="Add device"
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      style={{
        border: `2px dashed ${hover ? 'var(--text2)' : 'var(--field-line)'}`,
        // 12 -> 14 to match Card's corner. minHeight is only the floor for an
        // empty fleet; with any device present the grid row sets the height.
        borderRadius: 'var(--radius-card)', minHeight: 244, display: 'flex', flexDirection: 'column',
        alignItems: 'center', justifyContent: 'center', gap: 'var(--space-4)', cursor: 'pointer',
        transition: 'border-color 0.15s',
        userSelect: 'none',
      }}
    >
      <div style={{ fontSize: 'var(--fs-3xl)', color: hover ? 'var(--text2)' : 'var(--muted)', lineHeight: 1 }}>+</div>
      <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: hover ? 'var(--text2)' : 'var(--muted)', letterSpacing: 'var(--tracking-label)', textTransform: 'uppercase' }}>Provision Device</div>
    </div>
  );
}

// ── ProvisionWizard ──

const _ALEXA_PKGS = [
  'amazon.speech.davs.davcservice',
  'amazon.speech.sim',
  'com.amazon.alexa.beaconbroadcaster',
  'com.amazon.alexa.externalmediaplayer.fireos',
  'com.amazon.wha.mediabrowserservice',
  'com.amazon.whisperjoin.middleware',
  'com.amazon.whisperjoin.wss.wifiprovisioner',
  'com.amazon.device.smarthome.dshs.services',
  'com.amazon.mediaplayeragent',
  // Both proven on hardware to fight our manual wpa_supplicant.conf writes:
  // wifiprofilemanager re-asserts its own saved network profile through the
  // framework WifiManager path, silently overriding whatever we configure.
  'com.amazon.android.service.wifiprofilemanager',
  // smarthome's wifi adapter package — note pm disable alone does NOT stop
  // the native SmartHomeWifid binary (it's init-launched, not a Java
  // component), see persist.wifi.migrate.complete handling in
  // runDisableAlexa for the actual fix for that part.
  'com.amazon.device.smarthome.adapters.wifi',
];

// Steps that establish an ADB connection rather than needing one. They show
// "Retry Connection" on error, and they are the only steps runStep will enter
// without a live handle.
const CONNECT_STEPS = new Set([0, 1, 6]);


// Steps that carry operator-fixable input: a file picker or a field. Keep
// stable IDs here rather than flow-local positions so emOS and FireOS cannot
// drift when either flow gains a step.
const INPUT_STEPS = new Set([
  'install_magisk', 'wifi', 'install_em', 'build_emos', 'wifi_register',
]);

// Which mode each step has to run in.
//
// This matters because the Dot's only power source is the same micro-USB port
// carrying data, so pulling the cable POWERS IT OFF, and `reboot recovery` is
// a one-shot BCB flag. A replug is therefore a cold boot into Android, whatever
// phase the wizard thinks it is in. Reconnecting during the TWRP phase hands
// back an Android device that looks perfectly healthy.
//
// It is not a cosmetic mismatch. In Android `/dev/block/other-boot` resolves to
// boot_b, which holds amonet's B-slot unlock payload rather than a kernel, so
// retrying Patch Boot Image there would write over the unlock. The guard in
// runPatchBoot refuses that, and this exists so the operator finds out before
// they get as far as being refused.
const _STEP_MODE = {
  0: 'android',
  1: 'twrp', 2: 'twrp', 3: 'twrp', 4: 'twrp', 5: 'twrp',
  6: 'android', 7: 'android', 8: 'android', 9: 'android',
  10: 'android', 11: 'android', 12: 'android',
};


// TWRP is checked first: its banner is "omni_biscuit", which also contains
// "biscuit", so an Android-first test would call every TWRP device Android.
function _bannerMode(banner) {
  const b = (banner || '').toLowerCase();
  if (b.includes('omni') || b.includes('twrp') || b.includes('recovery')) return 'twrp';
  if (b.includes('csm') || b.includes('biscuit') || b.includes('crumpet') || b.includes('aeocp')) return 'android';
  return 'unknown';
}

const _MODE_NAME = { twrp: 'TWRP recovery', android: 'Android' };

// The userspace a device runs, as the tile and the detail header show it.
// FireOS native is FireOS 5 only (the FireOS flow refuses anything newer), so
// the two answers the device can give map to two labels. Null — old firmware,
// or a device that has never registered — shows nothing rather than a guess.
// Shorten TEXT to at most MAX characters by replacing its MIDDLE with "…",
// keeping the start and the end. Device labels differ at the end as often as
// the start ("… numbered 01" / "… numbered 02"), and a version's end is its
// build hash, so a plain trailing ellipsis would make two different things
// read the same. `tail` is how much of the end to keep. Callers put the full
// text in a title so nothing is lost, and still guard the container with CSS,
// since a character count is only an estimate of width in a proportional font.
// The two halves of a row that must not shunt: the NAME side shrinks and
// clips, the SIDE (status, signal, version) keeps its width. Every
// space-between row of user-supplied text uses both; without minWidth 0 a
// flex child will not shrink below its content, and a long name pushes its
// neighbour off the row.
// Longest label the rename and approve boxes accept. Mirrors em_labels.
// MAX_LABEL_LEN; tests/test_labels.py fails if they disagree. The server
// refuses a longer one either way — this only stops the typing.
const _MAX_LABEL = 32;

const _ROW_TEXT = { minWidth: 0, flex: '1 1 auto', overflow: 'hidden', whiteSpace: 'nowrap', textOverflow: 'ellipsis' };
const _ROW_SIDE = { flexShrink: 0, whiteSpace: 'nowrap', marginLeft: 'var(--space-5)' };

function _middleEllipsis(text, max, tail) {
  if (!text || text.length <= max) return text;
  const keepEnd = Math.min(tail ?? Math.max(2, Math.floor(max / 3)), max - 2);
  const keepStart = max - 1 - keepEnd;
  return text.slice(0, keepStart).trimEnd() + '…' + text.slice(text.length - keepEnd).trimStart();
}

// "emos-v0.9" as "0.9": the panel is already labelled emOS.
function _emosLabel(v) {
  return v ? String(v).replace(/^emos-v/, '') : '';
}

function _baseOsLabel(baseOs) {
  return baseOs === 'emos' ? 'emOS' : baseOs === 'fireos' ? 'FireOS 5' : null;
}

// What the Status tab's Link row reads, and in what colour.
//
// "wss (TLS)" in green is the check everybody runs before flipping
// REQUIRE_DEVICE_TLS, so it must not be printed for a link the controller has
// no token for. em_linkauth.decide rule 4 wants secure AND presented AND
// expected: a device connected over TLS with nothing on record clears the
// first two and is locked out by the flip, while its card looked perfect.
// Seen on the EA controller 2026-09-20 — one device logging "token presented
// but none on record" on every plane on every dial, reading green throughout.
//
// Encrypted is not authenticated, so a missing token is amber whatever the
// transport is: the row is the answer to "is this link safe", and green
// asserts more than the controller can support.
//
// An ABSENT linkTokenIssued is not a measurement. A dashboard served by an
// older controller has never heard of the field, so it keeps today's reading
// rather than claiming "no token" on every device at once — the same
// NULL-not-zero rule the rest of this file lives by.
function _linkRow(device) {
  if (!device.connected) {
    return device.linkRefused
      ? { label: `Refused: ${device.linkRefused.reason}`, color: 'var(--error)', refused: true }
      : { label: '—', color: undefined };
  }
  if (!device.linkTls) return { label: 'plain ws', color: 'var(--warn)' };
  return device.linkTokenIssued === false
    ? { label: 'wss (TLS) · no token', color: 'var(--warn)' }
    : { label: 'wss (TLS)', color: 'var(--ok)' };
}

// The kernel's word size from `uname -m`: "64-bit" or "32-bit". On biscuit it
// is what separates emOS on FireOS 5's kernel from emOS on FireOS 6's — same
// ARMv8 chip, both 3.18.19, one kernel built 32-bit.
//
// `armv8l` means a 64-bit kernel. The server is a 32-bit program, and an arm64
// kernel reports COMPAT_UTS_MACHINE ("armv8l") to 32-bit tasks rather than
// "aarch64"; a 32-bit ARM kernel never reports armv8l (it has no ARMv8
// architecture level and says armv7l, as the spare does). Measured 2026-09-19:
// EFF and NF on FireOS 5's arm64 kernel register as armv8l. Unrecognised
// values pass through as-is.
function _archShort(arch) {
  if (!arch) return null;
  if (/^(aarch64|arm64|armv8l|x86_64|amd64)$/.test(arch)) return '64-bit';
  if (/^(armv[1-7]l?|arm|i[3-6]86)$/.test(arch)) return '32-bit';
  return arch;
}

// The OS as shown per device: "emOS (64-bit)", "FireOS 5". The bitness is only
// added for emOS, the one base that runs on more than one kernel.
function _osLabel(d) {
  const os = _baseOsLabel(d.baseOs);
  const arch = d.baseOs === 'emos' ? _archShort(d.kernelArch) : null;
  return os && arch ? `${os} (${arch})` : os;
}

// "kernel 3.18.19" for the device header, beside _osLabel which already names
// the arch for emOS. Drops the build suffix ("+", "-gecb8cb46060-dirty");
// _kernelTitle keeps the full string for the tooltip.
function _kernelLabel(d) {
  const v = (d.kernelRelease || '').split(/[-+]/)[0];
  return v ? `kernel ${v}` : null;
}
function _kernelTitle(d) {
  return d.kernelArch ? `kernel ${d.kernelArch} ${d.kernelRelease || ''}`.trim() : null;
}

// What deleting a device leaves behind in Home Assistant (#375). The identity
// is derived from the serial — so a re-approved device keeps the name and MAC
// HA has already made an entry for — but the port is not, and the re-added one
// is allocated fresh. HA is left pointing at a port nobody listens on, and
// discovery will not offer it again. Naming that port is what the operator has
// to go and match in HA.
//
// A NULL port is a device that never had a satellite, so there is no number to
// name — the sentence still has to say it. `!= null` rather than a truthiness
// test, so a 0 is reported as 0 instead of swallowed: absence stores as NULL,
// never 0.
const _deleteHaWarning = (d) => {
  const who  = (d && (d.label || d.device_id)) || 'this device';
  const port = d && d.esphome_port != null ? ` on port ${d.esphome_port}` : '';
  return `Home Assistant keeps its entry for ${who}${port}. Delete it there `
       + `before adding this Echo back.`;
};

const _INIT_RC_APPEND = `
service mixer /system/bin/sh
    oneshot
    disabled
    user root

service echomuse /data/local/bin/start_server.sh
    user root
    group root system
    class late_start
`;

// Known-good Magisk release for this device/Android version. Checked
// against the uploaded file's SHA-256 before flashing — catches wrong-
// version uploads (e.g. a newer Magisk that doesn't support Android 5.1's
// non-namespaced su, or a corrupted download) before they hit TWRP.

// Which amonet's LK is in lk_a: 1, 2, or 0 for neither or unreadable. `head`
// is the partition's first eight bytes as hex: the MTK image magic, then the
// image's length, which tells amonet 1's LK (358,692 bytes) from v2.0.0's
// (359,232). v1.0.0 and v1.1.0 ship the same lk.bin, which carries 13,164
// bytes past its image. Each release writes its LK to both LK slots.
//
// It is the LK and not expdb that says which amonet runs. v2's fastbrick
// writes its kaeru payload to expdb (88 16 88 58 at its start), and a v1
// written over v2 can leave it there (#845). Find lk_a by its kernel
// GPT name: under both amonet TWRPs, by-name lk_a is a decoy file in tmpfs.
const _amonetLk = (head) => {
  const h = head.toLowerCase();
  if (h === '8816885824790500') return 1;
  if (h === '88168858407b0500') return 2;
  return 0;
};

// Was this Echo unlocked with amonet-biscuit v2.0.0 or later? v2.0.0
// (R0rt1z2, 10 Sep 2026) writes a newer preloader, LK and TrustZone, and
// FireOS 5 does not boot on them — so neither does EchoMuse, emOS included,
// since emOS runs the FireOS 5 kernel. Provisioning such a device ends in a
// flash that cannot boot, so the connect step refuses it up front.
//
// Decided from EVIDENCE of v2, never from the absence of v1. A probe that
// fails to run returns empty strings, and empty must read as "no evidence":
// refusing a working v1.1.0 device because `od` was missing would be the
// worse error. Three independent signs, any one of which is enough:
//
//   lk      — the first eight bytes of lk_a, as hex: see _amonetLk. Checked
//             in recovery only: it needs root.
//   twrp    — the TWRP version. v2 installs 3.7.0_9-0, v1 ships 3.2.3-0.
//             Compared numerically, so 3.10 is not read as older than 3.7.
//             3.7.0_9-bboeN is the exception: firebreak installs it on
//             v1 in place of 3.2.3, and its 64-bit kernel boots only on
//             v1's LK, so it is never evidence of v2.
//   release — the Android release that MATTERS: getprop in Android, but
//             /system's build.prop in recovery, because TWRP answers getprop
//             with its own ramdisk. FireOS 6 is Android 7.1; v1 boots only
//             FireOS 5, so a release of 6 or later on this board means v2.
const _unlockVerdict = ({ release = '', lk = '', twrp = '' }) => {
  const evidence = [];
  if (_amonetLk(lk) === 2) evidence.push('amonet 2\'s LK in lk_a');
  const tv = twrp.match(/(\d+)\.(\d+)/);
  if (tv && (+tv[1] > 3 || (+tv[1] === 3 && +tv[2] >= 7)) && !/^3\.7\.0_9-bboe\d+$/.test(twrp)) {
    evidence.push(`TWRP ${twrp}`);
  }
  const major = parseInt(release, 10);
  if (major >= 6) evidence.push(`Android ${release}, which is FireOS 6`);
  return { v2: evidence.length > 0, evidence };
};

// Which Echo this is, from the identity /system reports (in TWRP, read off
// /system by readFireosBuild, since TWRP answers getprop with its own). The
// boards the firmware knows (device/pkg/board); '' is neither, and the wizard
// refuses it. A model naming Amazon still passes as biscuit, but only when no
// codename was read: every Echo's brand is Amazon, and a Dot 3 (AEODN /
// donut_puffin) must never reach biscuit's boot patch.
const _echoBoard = (model = '', name = '') => {
  const m = model.trim(), n = name.trim().toLowerCase();
  if (m.toUpperCase() === 'AEORD' || n === 'radar_puffin') return 'radar';
  // Read off 41C8 (stock FireOS 6), 2026-11-01. TWRP's own strings are not
  // trusted here: in recovery the identity is read off /system.
  if (m.toUpperCase() === 'AEODN' || n === 'donut_puffin') return 'donut';
  // Echo Dot 3rd gen Refresh (crumpet, SLC NAND MT8167): ro.product.model=AEOCP,
  // ro.product.name=crumpet (verified off stock FireOS 6.5.7.4.1 /system/build.prop).
  if (m.toUpperCase() === 'AEOCP' || n === 'crumpet') return 'crumpet';
  if (n.includes('biscuit')) return 'biscuit';
  if (!n && m.toLowerCase().includes('amazon')) return 'biscuit';
  return '';
};

// Did the optional factory reset actually happen? Read from the probe
// runWipeData sends after `twrp wipe data` / `twrp wipe cache`, whose exit
// status says nothing. The probe prints:
//
//   DATA=<count of /data mounts>   — 0 means nothing below can be believed:
//                                    `[ -e ]` on an unmounted /data is false
//                                    for everything, which reads as wiped.
//   LEFT=<names>                   — which of Android's and EchoMuse's own
//                                    /data directories still exist. A factory
//                                    reset removes all of them.
//   CACHE=<names>                  — what is left in /cache. lost+found and
//                                    recovery/ (TWRP's own log) are expected.
//   _WIPECHK                       — the probe ran to the end.
//
// A wipe that left anything in /data fails the step. /cache only warns: stale
// cache is harmless, and TWRP writes to it itself.
const _wipeVerdict = (out) => {
  if (!out.includes('_WIPECHK')) {
    return { ok: false, why: 'The check after the wipe did not run, so nothing shows it worked.' };
  }
  const pick = k => ((out.match(new RegExp('^' + k + '=(.*)$', 'm')) || [])[1] || '').trim();
  if (!(parseInt(pick('DATA'), 10) > 0)) {
    return { ok: false, why: '/data would not mount after the wipe, so it could not be checked.' };
  }
  const left = pick('LEFT').split(/\s+/).filter(Boolean);
  if (left.length) {
    return { ok: false, why: `The wipe left ${left.map(d => '/data/' + d).join(', ')} behind.` };
  }
  const cache = pick('CACHE').split(/\s+/)
    .filter(n => n && n !== 'lost+found' && n !== 'recovery');
  return { ok: true, why: '', cacheLeft: cache };
};

// Is f1r30s.zip on the device? The probe prints F1R30S=yes when it is and
// _F1CHK when it ran to the end, so "absent" and "the probe never ran" stay
// apart: only a probe that ran may send the operator to the file picker.
function _f1r30sVerdict(out) {
  const text = out || '';
  const ran = text.includes('_F1CHK');
  return { ran, present: ran && /^F1R30S=yes$/m.test(text) };
}

// What the failure panel shows as the reason: the error's first paragraph.
// The rest (command output, hashes) stays in the transcript below it.
function _stepFailureReason(message) {
  return String(message || '').split(/\n\s*\n/)[0].trim();
}

// Did the extract leave a magiskboot the rest of the step can run? `unzip`
// exiting non-zero proves nothing by itself and its OUTPUT was never read:
// /sdcard/f1r30s.zip missing answers "can't open", the step logs that line
// and carries on, and the flow then patches nothing — no magiskboot, no
// init.csm.project.rc entry — leaving a device that runs perfectly from
// `sh /data/local/bin/start_server.sh` and is dead after every reboot. Nothing
// downstream fails when magiskboot is missing, because every magiskboot call
// below logs its own output and ignores it. So the probe prints:
//
//   MAGISKBOOT=yes  — present and executable
//   _MBCHK          — the probe ran to the end
//
// Two answers are being kept apart and neither of them is "yes": a check that
// could not run must not read as a pass, which is what `_CLEARCHK` and
// `_WIPECHK` exist for.
const _magiskbootVerdict = (out = '') => {
  if (!out || !out.includes('_MBCHK')) {
    return { ok: false, why:
      'The check after the extract produced no output at all, so it never ran — '
      + 'this says nothing about whether the archive unpacked.' };
  }
  if (!/^MAGISKBOOT=yes$/m.test(out)) {
    return { ok: false, why:
      'unzip did not leave an executable magiskboot at /tmp/bin/magiskboot. '
      + 'Nothing has been patched or flashed. Check that /sdcard/f1r30s.zip is '
      + 'on the device and retry this step.' };
  }
  return { ok: true, why: '' };
};

// Is the magisk.db on the device the one the controller served? Measured at 0
// bytes where it was 36864, with the controller healthy and magiskd then
// refusing every su ("sqlite3_exec: no such table: policies"). `cp` returning
// 0 says the copy happened, not what it copied: push() returns without
// draining — busybox cat on TWRP never closes stdout, so the next shell
// command is the sequencing — and a cp that runs before cat has flushed
// leaves a 0-byte source, a 0-byte destination, chmod still applied and
// nothing anywhere saying so. Intermittent, and the same inputs succeed on a
// retry, which is what makes it worth reading back rather than re-running.
//
//   DB=<bytes>  — the size of the INSTALLED file, read off the device
//   _DBCHK      — the probe ran to the end
//
// `wc -c < file` rather than reading the bytes back: it is one applet in a
// recovery that already has unzip, dd and cpio, and the number is the thing
// being asserted. A probe that answered nothing is never a match — "we could
// not measure this" and "this is zero" are different facts and only one of
// them is the reported bug.
const _preseedVerdict = (out = '', want) => {
  if (!out || !out.includes('_DBCHK')) {
    return { ok: false, why:
      'The check after installing magisk.db produced no output at all, so it '
      + 'never ran — this says nothing about what is on the device.' };
  }
  const got = ((out.match(/^DB=(\d+)/m) || [])[1] || '');
  if (!got) {
    return { ok: false, why:
      'Could not read the size of /data/adb/magisk.db on the device, so there '
      + 'is no evidence the copy landed. Retry this step; if it keeps failing, '
      + 'check free space on /data.' };
  }
  if (!want) {
    return { ok: false, why:
      'The controller served a 0-byte magisk.db, which is exactly the file that '
      + 'makes magiskd refuse every su. Nothing has been installed; retry the '
      + 'step, and report it if the controller keeps serving an empty file.' };
  }
  if (+got !== want) {
    return { ok: false, why:
      `magisk.db is ${got} bytes on the device, expected ${want}. The push or `
      + 'the copy did not land, so magiskd will reject every su request with '
      + '"no such table: policies" until it does. Retry this step — nothing '
      + 'else has been changed.' };
  }
  return { ok: true, why: '' };
};

// ── SSIDs and passphrases ───────────────────────────────────────────────────
//
// An SSID is 0-32 arbitrary octets (IEEE 802.11): spaces, quotes,
// backslashes, UTF-8 and bytes that are not text at all are all valid, and
// all of them must work. So an SSID is handled as BYTES and written to
// wpa_supplicant as HEX (`ssid=426f6227...`), which it accepts for any SSID
// and which has nothing in it for a shell or a conf file to misread. The
// passphrase is written as the 64-hex PSK WPA2 derives from it, for the same
// reason; the plain passphrase never reaches the device.
//
// wpa_cli prints SSIDs through hostap's printf_encode: `"` and `\` are
// backslash-escaped, ESC/LF/CR/TAB are \e \n \r \t, and any other byte
// outside 0x20-0x7e is \xNN. _wpaUnescape reverses exactly that. Mirrored in
// the firmware (internal/wifi/ssid.go) and em_wifi.py.
function _wpaUnescape(s) {
  const out = [];
  const esc = { '\\': 92, '"': 34, e: 27, n: 10, r: 13, t: 9 };
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === '\\' && i + 1 < s.length) {
      const n = s[i + 1];
      if (n === 'x' && /^[0-9a-fA-F]{2}$/.test(s.slice(i + 2, i + 4))) {
        out.push(parseInt(s.slice(i + 2, i + 4), 16));
        i += 3;
        continue;
      }
      if (esc[n] !== undefined) { out.push(esc[n]); i++; continue; }
    }
    const code = s.codePointAt(i);
    if (code < 0x80) out.push(code);
    else {
      // Not something printf_encode produces, but never drop it.
      const ch = String.fromCodePoint(code);
      out.push(...new TextEncoder().encode(ch));
      i += ch.length - 1;
    }
  }
  return Uint8Array.from(out);
}

function _bytesHex(b) {
  return Array.from(b, x => x.toString(16).padStart(2, '0')).join('');
}

function _hexBytes(h) {
  return Uint8Array.from((h.match(/../g) || []).map(x => parseInt(x, 16)));
}

// For display only: invalid UTF-8 shows as U+FFFD. Never used to address a
// network — that is what the bytes are for.
function _ssidText(b) {
  return new TextDecoder('utf-8').decode(b);
}

// Why an SSID cannot be used, or null. Hidden APs advertise all-zero bytes.
function _ssidProblem(b) {
  if (!b.length || b.every(x => x === 0)) return 'Choose a network first.';
  if (b.length > 32) return `That network name is ${b.length} bytes; the limit is 32.`;
  return null;
}

// Why a passphrase cannot be used, or null. WPA2-Personal allows 8-63
// printable ASCII characters, or a raw 64-hex PSK; empty is an open network.
function _pskProblem(psk) {
  if (!psk || /^[0-9a-fA-F]{64}$/.test(psk)) return null;
  if (psk.length < 8 || psk.length > 63) {
    return `A WiFi password is 8-63 characters (this one is ${psk.length}).`;
  }
  if (!/^[\x20-\x7e]+$/.test(psk)) {
    return 'A WiFi password can only contain printable ASCII characters '
         + '(letters, digits, spaces and punctuation).';
  }
  return null;
}

// The conf line for an SSID, in the FireOS flow's file. Quoted — the form
// FireOS's framework has always been given — whenever that can hold it:
// wpa_supplicant ends a quoted string at its LAST double quote, so `"` and `\\`
// inside are literal. Hex for control bytes and anything not UTF-8, which a
// line-based conf cannot carry quoted. Same rule as ssidLine in the firmware;
// both forms verified against wpa_supplicant 2.10 parsing a real conf.
function _confSsid(b) {
  let text = null;
  try { text = new TextDecoder('utf-8', { fatal: true }).decode(b); } catch { /* not UTF-8 */ }
  const quotable = text !== null && b.every(x => x >= 0x20 && x !== 0x7f);
  return quotable ? `ssid="${text}"` : `ssid=${_bytesHex(b)}`;
}

// The 64-hex PSK for a passphrase: PBKDF2-HMAC-SHA1, the SSID as salt, 4096
// rounds, 32 bytes (IEEE 802.11i). A 64-hex input is already a PSK.
async function _wpaPsk(psk, ssidBytes) {
  if (/^[0-9a-fA-F]{64}$/.test(psk)) return psk.toLowerCase();
  const key = await crypto.subtle.importKey(
    'raw', new TextEncoder().encode(psk), 'PBKDF2', false, ['deriveBits']);
  const bits = await crypto.subtle.deriveBits(
    { name: 'PBKDF2', hash: 'SHA-1', salt: ssidBytes, iterations: 4096 }, key, 256);
  return _bytesHex(new Uint8Array(bits));
}

// The bytes of one exported data symbol in a 32-bit little-endian ELF shared
// library, or null. Used to read MediaTek's compiled WiFi NVRAM default out of
// the device's own libcustom_nvram.so (see ensureWifiNvram), so nothing of
// Amazon's is shipped: the data comes off the device it is written back to.
// Looks the name up in .dynsym and maps its address through the PT_LOAD
// segments; anything it does not understand is null, never a guess.
const _elfSymbol = (bytes, name) => {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (u8.length < 52 || u8[0] !== 0x7f || u8[1] !== 0x45 || u8[2] !== 0x4c || u8[3] !== 0x46
      || u8[4] !== 1 || u8[5] !== 1) return null;
  const dv = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const u16 = o => dv.getUint16(o, true), u32 = o => dv.getUint32(o, true);
  try {
    const phoff = u32(28), shoff = u32(32);
    const phentsize = u16(42), phnum = u16(44), shentsize = u16(46), shnum = u16(48);
    const loads = [];
    for (let i = 0; i < phnum; i++) {
      const p = phoff + i * phentsize;
      if (u32(p) === 1) loads.push({ vaddr: u32(p + 8), off: u32(p + 4), filesz: u32(p + 16) });
    }
    const sec = i => { const s = shoff + i * shentsize;
      return { type: u32(s + 4), off: u32(s + 16), size: u32(s + 20), link: u32(s + 24) }; };
    const want = new TextEncoder().encode(name);
    for (let i = 0; i < shnum; i++) {
      const s = sec(i);
      if (s.type !== 11) continue;                       // SHT_DYNSYM
      const strOff = sec(s.link).off;
      for (let j = 0; j < s.size / 16; j++) {
        const e = s.off + j * 16;
        const n = strOff + u32(e);
        if (want.some((b, k) => u8[n + k] !== b) || u8[n + want.length] !== 0) continue;
        const value = u32(e + 4), size = u32(e + 8);
        const seg = loads.find(l => l.vaddr <= value && value + size <= l.vaddr + l.filesz);
        if (!seg || !size) return null;
        const at = seg.off + value - seg.vaddr;
        return at + size <= u8.length ? u8.slice(at, at + size) : null;
      }
    }
  } catch { return null; }
  return null;
};

// An NVRAM record as libnvram writes it to /data/nvram: the data, then 0xAA,
// then an 8-bit checksum that ADDS the even-indexed bytes and XORs the odd
// ones. Derived from biscuit's own files 2026-09-19 — WIFI (514 bytes, the
// same on EFF and VVV) and WIFI_CUSTOM (6) both reproduce exactly.
const _nvramRecord = (data) => {
  let cs = 0;
  for (let i = 0; i < data.length; i++) cs = (i % 2 ? (cs ^ data[i]) : (cs + data[i])) & 0xff;
  const out = new Uint8Array(data.length + 2);
  out.set(data); out[data.length] = 0xaa; out[data.length + 1] = cs;
  return out;
};

// WiFi security labels, used in the network picker and in error messages.
// Module scope so WifiPanel and the wizard's step runners share one set.
const _SECURITY_LABEL = {
  wpa2: 'WPA2', wpa3: 'WPA3', open: 'Open', wep: 'WEP', enterprise: 'Enterprise',
};

const _MAGISK_FILENAME = 'Magisk-v17.3.zip';
// f1r30s.zip from R0rt1z2's XDA thread: the one build this flow has been run
// with. Rooting leaves it on /sdcard; a wipe or a tidy-up removes it, and the
// wizard then asks for it rather than failing (UAT 2026-10-11).
const _F1R30S_PATH   = '/sdcard/f1r30s.zip';
const _F1R30S_SHA256 = 'f1e522fb3b86a6c90d559e7b8085501ffc59165850310b39468a3acfbff5bbc8';
const _MAGISK_SHA256    = '18e46b16b25ebe691c282fe311beccd4811cd533848a64e2efbd754fb85efde7';

// Is this an EchoMuse server binary? Checked before the install step pushes
// anything, because nothing after it would notice: the step verifies the copy
// by SIZE, so a wrong file installs cleanly, logs "EchoMuse installed", and
// the device then boots without a server that can register — out of reach of
// OTA too. Found 2026-09-18 when the escrowed boot image was picked as the
// custom build on VVV.
//
// Two tests: a 32-bit ARM ELF (the header's class byte and e_machine 0x28),
// and our own module path, which Go compiles in hundreds of times (352 in a
// v2.15.0-37 build, 335 in the v2.15.0 release, 0 in a boot image). It
// cannot say the binary will LOAD on this device — that needs running it,
// and the server has no mode that does only that.
function _serverBinaryVerdict(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  if (u8.length < 52 || u8[0] !== 0x7f || u8[1] !== 0x45 || u8[2] !== 0x4c || u8[3] !== 0x46) {
    const head = new TextDecoder('latin1').decode(u8.slice(0, 8)).replace(/[^\x20-\x7e]/g, '.');
    return { ok: false, reason: `That file is not a program at all (it starts "${head}"). `
      + 'Choose the EchoMuse server binary.' };
  }
  const machine = u8[18] | (u8[19] << 8);
  if (u8[4] !== 1 || machine !== 0x28) {
    return { ok: false, reason: 'That is a program, but not a 32-bit ARM one, so it cannot run '
      + 'on an Echo. Choose the EchoMuse server binary built for the device.' };
  }
  if (!new TextDecoder('latin1').decode(u8).includes('github.com/wilbowes/EchoMuse/')) {
    return { ok: false, reason: 'That is an ARM program, but not an EchoMuse server. '
      + 'Choose the EchoMuse server binary.' };
  }
  return { ok: true, reason: '' };
}

async function _sha256Hex(buf) {
  const digest = await crypto.subtle.digest('SHA-256', buf);
  return Array.from(new Uint8Array(digest)).map(b => b.toString(16).padStart(2, '0')).join('');
}

// Steps:
//  0  connect_android  — connect in Android mode, verify FireOS 5, reboot to recovery
//  1  connect_twrp     — reconnect once TWRP menu appears
//  2  patch_boot       — SELinux cmdline + init.rc in one boot image pass  [auto]
//  3  install_magisk   — flash Magisk 17.3 via twrp install                [file]
//  4  preseed_db       — push pre-seeded magisk.db                         [auto]
//  5  reboot           — reboot device to Android                          [button]
//  6  reconnect        — reconnect ADB after Android boots                 [button]
//  7  verify_root      — confirm su works                                  [auto]
//  8  disable_alexa    — silence OOBE + pm disable BEFORE wifi            [auto]
//  9  debloat          — pm hide bloat pkgs + service.d daemon-stop script [auto]
// 10  wifi             — configure WiFi network                            [inputs]
// 11  install_em       — push binary + startup script                      [file]
const _WIZARD_STEPS = [
  { id: 'connect_android', label: 'Connect Device',     desc: 'Connect the Echo Dot via USB. Device should be on and booted into Android. Appears as "AEOBC" in the USB picker.' },
  { id: 'connect_twrp',    label: 'Connect to TWRP',   desc: 'Wait for TWRP recovery to appear, then reconnect. Appears as "Echo" in the USB picker.' },
  { id: 'patch_boot',      label: 'Patch Boot Image',  desc: 'Apply SELinux permissive patch and add init.rc service entries.' },
  { id: 'install_magisk',  label: 'Install Magisk',    desc: 'Flash Magisk 17.3 for persistent root access.' },
  { id: 'preseed_db',      label: 'Pre-seed Root DB',  desc: 'Grant root to ADB shell without a screen prompt.' },
  { id: 'reboot',          label: 'Reboot to Android', desc: 'Reboot device to Android.' },
  { id: 'reconnect',       label: 'Reconnect',         desc: 'Re-connect ADB as soon as the device appears as "AEOBC" in the USB picker — no need to wait for it to finish booting, the next step does that.' },
  { id: 'verify_root',     label: 'Verify Root',       desc: 'Confirm Magisk root is working.' },
  { id: 'disable_alexa',   label: 'Disable Alexa',     desc: 'Silence the Amazon setup assistant and disable the Alexa voice pipeline, before the device ever reaches WiFi.' },
  { id: 'debloat',         label: 'Debloat',           desc: 'Hide non-essential Amazon packages and stop background daemons (~130MB RAM freed).' },
  { id: 'wifi',            label: 'Configure WiFi',    desc: 'Connect the device to your local WiFi network.' },
  { id: 'install_em',      label: 'Install EchoMuse',  desc: 'Push server binary and startup script to device.' },
  // Mandatory, not skippable. Every provisioned device carries the runtime,
  // which removes a whole class of "I enabled on-device wake word and nothing
  // happened" — the assets are not in the firmware, so without this step the
  // capability is advertised by a device that cannot actually use it. USB is
  // also much better suited to 15MB than the shell plane.
  { id: 'install_oww',     label: 'Wake Word Assets',  desc: 'Push the ONNX runtime and wake models (~15MB) used for on-device wake word detection.' },
];

// Transcript styling only — copy uses e.msg verbatim.
function _wizardLogClass(msg, type) {
  if (type === 'head') return 'em-console__line--head';
  if (type === 'error') return 'em-console__line--error';
  if (type === 'ok') return 'em-console__line--ok';
  if (type === 'warn') return 'em-console__line--warn';
  if (/^Waiting for|still waiting on|^\s+\[\d+s\]/.test(msg)) return 'em-console__line--wait';
  if (/^  adb:/.test(msg)) return 'em-console__line--adb';
  if (/^Error:/.test(msg)) return 'em-console__line--error';
  if (/^  →/.test(msg)) return 'em-console__line--detail';
  return 'em-console__line--info';
}

// The emOS flow. Nine steps against thirteen, and the four that go are the
// four that only ever existed to obtain root inside Android:
//
//   Patch Boot Image   emOS loads no SELinux policy at all, so the permissive
//                      cmdline has nothing to act on, and the init.rc entries
//                      are replaced by emOS's own service table. THE MOST
//                      DANGEROUS STEP IN THE WIZARD — in the wrong mode it
//                      writes over the amonet unlock payload — and it is
//                      simply not needed.
//
//                      This used to say the cmdline was inert because LK
//                      appends its own androidboot.selinux=enforce after ours.
//                      That reason is WRONG and the measurement is the other
//                      way round: on FireOS, ro.boot.selinux commits
//                      `permissive` with both values on the cmdline, because
//                      androidboot.* becomes a read-only property and those
//                      are write-once — so the FIRST occurrence wins, and LK
//                      splices the image cmdline in ahead of its own enforce.
//                      Measured on 0C95 and 71VVV, 2026-09-06: getenforce
//                      Permissive, ro.boot.selinux permissive. The patch works
//                      and the FireOS flow depends on it; do not remove it on
//                      the strength of the old sentence. It is dropped here
//                      only because emOS has no policy to be permissive about.
//   Install Magisk     we never boot Android; TWRP is already root.
//   Pre-seed Root DB   only meaningful with Magisk.
//   Verify Root        nothing downstream depends on Android root.
//
// Disable Alexa goes too, and dropping it is what removed the last reason to
// boot Android at all: it never worked (see runDisableAlexa — she talks
// regardless), and the userspace it silences is about to be replaced. Debloat
// goes with it, since its package list targets a userspace being deleted and
// its Magisk service.d script lives in the image being overwritten.
//
// WiFi moves to the END and is done over the console against emOS's own
// wpa_supplicant — the real radio, so a network this hardware cannot join is
// refused at pick time rather than after a flash.
//
// No wake word step (removed 2026-11-15): the controller pushes the runtime
// and models over WiFi as soon as the Echo first connects (em_reconcile ->
// em_oww_sync), and until they land the Echo reports `degraded` with the
// reason, so nothing claims to listen that cannot. Pushing ~15MB through TWRP
// first only lengthened the one part of the run with no way back.
//
// `mode` is what the device must be in for the step: ONE switch in the whole
// flow, at Connect to TWRP. The last two are 'serial': by then the device runs
// emOS, adbd is gone, and the console is a USB CDC-ACM port reached through
// Web Serial, so the ADB mode check does not apply to them.
//
// Code addresses these steps by id (_E below), never by position, so a step
// can come or go without renumbering the runner and the panels.
const _EMOS_STEPS = [
  { id: 'connect_android', mode: 'android', label: 'Connect Device',    desc: 'Connect the Echo via USB. It can be booted into Android or already in TWRP. Appears as "AEOBC" or "AEORD" (Android) or "Echo" (TWRP) in the USB picker.' },
  { id: 'connect_twrp',    mode: 'twrp',    label: 'Connect to TWRP',   desc: 'Wait for the device to reach TWRP, then reconnect — it appears as "Echo" in the USB picker. Everything after this happens there.' },
  { id: 'escrow_boot',     mode: 'twrp',    label: 'Escrow Boot Image', desc: 'Read the stock boot partition off the device and keep a copy. This one file is both the build input and your backup if we need to roll back.' },
  { id: 'install_em',      mode: 'twrp',    label: 'Install EchoMuse',  desc: 'Push the server binary, startup script and TLS credentials to /data, which survives the boot-partition write.' },
  { id: 'build_emos',      mode: 'twrp',    label: 'Build emOS',        desc: 'The controller repacks your own escrowed image with the emOS init, reusing your kernel and device trees.' },
  { id: 'flash_emos',      mode: 'twrp',    label: 'Flash and Verify',  desc: 'Write the built image to the boot partition and read it back to confirm it landed.' },
  { id: 'reboot_watch',    mode: 'serial',  label: 'Reboot and Watch',  desc: 'Reboot into emOS and follow the first boot over the USB serial console while the ring fills.' },
  { id: 'wifi_register',   mode: 'serial',  label: 'Configure WiFi',    desc: 'Scan and join a network using the device’s own radio, then wait for it to register with the controller.' },
];

// Position of each emOS step by id.
const _E = Object.fromEntries(_EMOS_STEPS.map((s, i) => [s.id, i]));
const _EMOS_STEP_MODE = Object.fromEntries(_EMOS_STEPS.map((s, i) => [i, s.mode]));
// Steps driven over the serial console rather than ADB.
const _EMOS_SERIAL_STEPS = new Set(_EMOS_STEPS.flatMap((s, i) => s.mode === 'serial' ? [i] : []));
// The emOS flow reconnects only once, at TWRP, and never returns to Android.
const _EMOS_CONNECT_STEPS = new Set([_E.connect_android, _E.connect_twrp]);

// ── WifiPanel ──

// `ready` is whatever transport this panel is driving — an ADB handle in the
// FireOS flow, the serial console in the emOS one. Only its truthiness is
// used, to disable the buttons when there is nothing to talk to.
//
// onSkip and onAbort are optional. onAbort means nothing in the emOS flow —
// by this point the boot partition is written, so there is no provisioning
// left to abort.
//
// onSkip DOES apply to both, which this said it did not. /data survives the
// boot-partition write, so a device re-provisioned, or moved across from
// FireOS, arrives with a working wpa_supplicant.conf and associates during the
// previous step — the ring runs its closing sweep while this panel is still
// asking for a network. Skipping runs the registration wait alone; it is
// registration, not the join, that is the step's success condition.
function WifiPanel({ ready, wifiSsid, setWifiSsid, wifiPsk, setWifiPsk, onScan, networks, onConnect, onSkip, onAbort }) {
  const [scanning, setScanning] = useState(false);
  const [showPsk, setShowPsk]   = useState(false);

  async function doScan() {
    setScanning(true);
    await onScan();
    setScanning(false);
  }

  return (
    <div style={{ marginBottom: 'var(--space-6)', display: 'flex', flexDirection: 'column', gap: 'var(--space-5)' }}>

      {/* Scan row */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-4)' }}>
        <Pill small onClick={doScan} disabled={scanning || !ready}>
          {scanning ? 'Scanning…' : 'Scan for networks'}
        </Pill>
        {networks.length > 0 && (
          <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>
            {networks.length} network{networks.length !== 1 ? 's' : ''} found
          </span>
        )}
      </div>

      {/* Network list */}
      {networks.length > 0 && (
        <div style={{
          border: '1px solid var(--border-soft)', borderRadius: 'var(--radius-md)', overflow: 'hidden',
          maxHeight: 140, overflowY: 'auto',
        }}>
          {networks.map(n => {
            // A network the radio cannot join is shown, greyed, with the
            // reason. Hiding it would leave someone hunting for a network
            // they can see on their phone; offering it silently costs them
            // twenty seconds of SCANNING and no explanation.
            const blocked = n.blocker;
            return (
            <div key={n.ssid}
              {...asButton(() => { if (!blocked) setWifiSsid(n.ssid); }, { disabled: !!blocked })}
              title={blocked || ''}
              style={{
                padding: 'var(--space-3) var(--space-5)', display: 'flex', justifyContent: 'space-between', alignItems: 'center',
                background: wifiSsid === n.ssid ? 'rgba(64,88,120,0.12)' : 'transparent',
                borderBottom: '1px solid var(--sunken)',
                cursor: blocked ? 'not-allowed' : 'pointer',
                opacity: blocked ? 0.5 : 1,
              }}>
              <span title={n.ssid} style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)', color: wifiSsid === n.ssid ? 'var(--accent)' : 'var(--text)', ..._ROW_TEXT }}>
                {n.ssid}
              </span>
              <span style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)', ..._ROW_SIDE }}>
                {[n.securityLabel, (n.bands || []).join('+'), `${n.signal} dBm`]
                  .filter(Boolean).join(' · ')}
              </span>
            </div>
          );})}
        </div>
      )}

      {/* Manual SSID entry */}
      <div>
        <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--text2)', letterSpacing: 'var(--tracking-label)', marginBottom: 'var(--space-2)' }}>SSID</div>
        <input
          type="text" value={wifiSsid} onChange={e => setWifiSsid(e.target.value)}
          aria-label="SSID" placeholder="Select above or type network name"
          className="em-inset em-input" style={{ width: '100%' }}
        />
      </div>

      {/* Password */}
      <div>
        <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--text2)', letterSpacing: 'var(--tracking-label)', marginBottom: 'var(--space-2)' }}>PASSWORD</div>
        <div style={{ display: 'flex', gap: 'var(--space-3)', alignItems: 'center' }}>
          <input
            type={showPsk ? 'text' : 'password'} value={wifiPsk} onChange={e => setWifiPsk(e.target.value)}
            aria-label="Password" placeholder="WPA passphrase"
            className="em-inset em-input" style={{ flex: 1 }}
            onKeyDown={e => e.key === 'Enter' && wifiSsid && onConnect()}
          />
          <button onClick={() => setShowPsk(v => !v)} style={{
            background: 'var(--hairline)', border: '1px solid var(--border-soft)', borderRadius: 'var(--radius-md)',
            fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)',
            padding: '0 var(--space-4)', cursor: 'pointer', flexShrink: 0,
          }}>{showPsk ? 'hide' : 'show'}</button>
        </div>
      </div>

      {/* Actions */}
      <div style={{ display: 'flex', gap: 'var(--space-4)', flexWrap: 'wrap' }}>
        <Pill accent onClick={onConnect} disabled={!wifiSsid || !ready}>Connect</Pill>
        {onSkip  && <Pill small onClick={onSkip}>Skip (already connected)</Pill>}
        {onAbort && <Pill small danger onClick={onAbort}>Abort provisioning</Pill>}
      </div>
    </div>
  );
}

// md5 rather than SHA-256, and that is not a security choice: the device side
// is whatever md5sum the recovery has (see deviceTools), so this is the hash
// both ends can compute.
// crypto.subtle has no md5, so it is implemented here — 40 lines against a
// dependency the CSP would block anyway.
function _md5Hex(bytes) {
  const s = new Uint8Array(bytes);
  const K = new Int32Array(64);
  for (let i = 0; i < 64; i++) K[i] = (Math.abs(Math.sin(i + 1)) * 4294967296) | 0;
  const S = [7,12,17,22,7,12,17,22,7,12,17,22,7,12,17,22,
             5,9,14,20,5,9,14,20,5,9,14,20,5,9,14,20,
             4,11,16,23,4,11,16,23,4,11,16,23,4,11,16,23,
             6,10,15,21,6,10,15,21,6,10,15,21,6,10,15,21];
  const n = s.length;
  const withPad = ((n + 8) >> 6 << 6) + 64;
  const M = new Uint8Array(withPad);
  M.set(s);
  M[n] = 0x80;
  const bits = n * 8;
  new DataView(M.buffer).setUint32(withPad - 8, bits >>> 0, true);
  new DataView(M.buffer).setUint32(withPad - 4, Math.floor(bits / 4294967296), true);
  let a0 = 0x67452301, b0 = 0xefcdab89, c0 = 0x98badcfe, d0 = 0x10325476;
  const w = new Int32Array(16);
  const dv = new DataView(M.buffer);
  for (let off = 0; off < withPad; off += 64) {
    for (let i = 0; i < 16; i++) w[i] = dv.getInt32(off + i * 4, true);
    let A = a0, B = b0, C = c0, D = d0;
    for (let i = 0; i < 64; i++) {
      let F, g;
      if (i < 16)      { F = (B & C) | (~B & D);        g = i; }
      else if (i < 32) { F = (D & B) | (~D & C);        g = (5 * i + 1) & 15; }
      else if (i < 48) { F = B ^ C ^ D;                 g = (3 * i + 5) & 15; }
      else             { F = C ^ (B | ~D);              g = (7 * i) & 15; }
      F = (F + A + K[i] + w[g]) | 0;
      A = D; D = C; C = B;
      B = (B + ((F << S[i]) | (F >>> (32 - S[i])))) | 0;
    }
    a0 = (a0 + A) | 0; b0 = (b0 + B) | 0; c0 = (c0 + C) | 0; d0 = (d0 + D) | 0;
  }
  const out = new Uint8Array(16);
  new DataView(out.buffer).setInt32(0, a0, true);
  new DataView(out.buffer).setInt32(4, b0, true);
  new DataView(out.buffer).setInt32(8, c0, true);
  new DataView(out.buffer).setInt32(12, d0, true);
  return Promise.resolve(
    Array.from(out).map(b => b.toString(16).padStart(2, '0')).join(''));
}

// Which shell tools this recovery actually has, resolved once per connection.
//
// The wizard used to write `busybox md5sum` and `busybox dd` literally, and
// busybox is not something a recovery is guaranteed to have. It depends on
// what has been installed on that device rather than on the TWRP version: a
// stock FireOS 6 install carries toybox, with md5sum and dd on PATH and no
// busybox at all, while a device with a root component added may well have
// both. So neither form can be assumed and both have to be tried.
//
// Measured 2026-09-13 on G090LF1A2B3C4D5E, TWRP 3.7.0_9-0, stock FireOS 6:
// `busybox md5sum` exits 127 and produces an empty string, which surfaced as
// "start_server.sh reads unreadable" on a device whose script was installed
// perfectly. The transfer was fine; the CHECK could not run.
//
// The plain name is preferred and busybox is the fallback rather than the
// other way round: the escrow step has always used a bare `dd` and works
// everywhere it has been run, so plain is the form with evidence behind it.
//
// Resolved by RUNNING each candidate rather than by looking for the binary.
// `command -v` answers about PATH, and busybox applets are not on it — the
// question is whether the command works, which is the same distinction the
// TWRP `su` shim taught us when a file that existed could not execute.
// `sync` is in here because it is the DURABILITY BARRIER on every
// partition write, not a convenience: dd returns once the kernel has the
// bytes, and sync() is what waits for them to reach the device. A
// recovery without it has to be refused rather than written to with no
// barrier and nothing saying so.
const _TOOL_NAMES = ['md5sum', 'dd', 'base64', 'tee', 'sync'];

async function deviceTools(c) {
  if (c._tools) return c._tools;
  const probe = _TOOL_NAMES.map(n =>
    `for t in "${n}" "busybox ${n}"; do `
    + `if $t </dev/null >/dev/null 2>&1; then echo "TOOL ${n} $t"; break; fi; done`
  ).join('; ');
  const out = await c.shell(probe);
  const tools = {};
  for (const m of out.matchAll(/^TOOL (\S+) (.+)$/gm)) tools[m[1]] = m[2].trim();

  // Whether this dd accepts `conv=`. toybox builds it optionally and a stock
  // FireOS 6 recovery has it compiled OUT: the command exits with
  // "dd: conv option disabled" having written nothing at all, which on a
  // partition write reads as 180MB/s and a read-back that still holds the old
  // image. Measured 2026-09-13 on G090LF1A2B3C4D5E; the device was never
  // modified, because a dd that refuses its arguments does nothing.
  //
  // Asked with a one-byte write to a temp file rather than by parsing a
  // version, and the fallback is simply to drop the flag — the callers
  // already follow every write with `sync`, and the read-back after
  // drop_caches is what actually proves a write landed.
  if (tools.dd) {
    const conv = await c.shell(
      `${tools.dd} if=/dev/zero of=/tmp/.em_ddconv bs=1 count=1 conv=fsync `
      + `>/dev/null 2>&1 && echo CONV_OK; rm -f /tmp/.em_ddconv`);
    tools.ddConv = /CONV_OK/.test(conv) ? ' conv=fsync' : '';
  }
  c._tools = tools;
  const missing = _TOOL_NAMES.filter(n => !tools[n]);
  if (missing.length) {
    // Named rather than substituted with a guess. A wrong tool here writes a
    // partition or verifies one, and "command not found" swallowed into an
    // empty string is what made this cost an evening in the first place.
    throw new Error(
      `This recovery has no usable ${missing.join(', ')} — the wizard needs `
      + `${missing.length > 1 ? 'them' : 'it'} to verify what it writes, so `
      + `nothing has been written. Please report this with the TWRP version `
      + `from step 1.`);
  }
  return tools;
}

// Hand the operator a file. Used for the escrowed boot image, which must exist
// somewhere that survives this tab being closed.
function _downloadBytes(bytes, filename) {
  const url = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }));
  const a = document.createElement('a');
  a.href = url; a.download = filename;
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// Whose escrowed boot image is this (#1345). Two Dots of one model on one
// FireOS build escrow byte-identical images, so the md5 alone named both files
// the same and the browser saved the second as "(1)". The serial's last four
// tell a person which Echo a file came from; em_escrow on the controller is
// what actually stops a restore writing another Echo's image.
const _SERIAL_RE = /^[A-Za-z0-9]{6,32}$/;

function escrowFileName(prefix, serial, md5) {
  const tag = _SERIAL_RE.test(serial || '') ? `${serial.slice(-4).toUpperCase()}-` : '';
  return `${prefix}-${tag}${md5.slice(0, 8)}.img`;
}

// The parts of a v0 boot header that belong to the board, not the build:
// where LK loads the kernel and tags, the page size, and the `bootopt=` that
// kaeru reads to pick the kernel's width (an emOS image keeps all four from
// the stock image it was built from, em_emos_build). Product name is empty in
// every vendor image read so far (donut, radar), so it cannot help.
function bootHeaderShape(bytes) {
  if (!bytes || bytes.length < 576) return null;
  if (new TextDecoder().decode(bytes.slice(0, 8)) !== 'ANDROID!') return null;
  const v = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const cmd = new TextDecoder().decode(bytes.slice(64, 576)).split('\0')[0];
  const opt = cmd.match(/(?:^|\s)bootopt=(\S+)/);
  return { kernelAddr: v.getUint32(12, true), tagsAddr: v.getUint32(32, true),
           pageSize: v.getUint32(36, true), bootopt: opt ? opt[1] : '' };
}

function sameBootShape(a, b) {
  return !!a && !!b && a.kernelAddr === b.kernelAddr && a.tagsAddr === b.tagsAddr
    && a.pageSize === b.pageSize && a.bootopt === b.bootopt;
}

// May a restore write, and what is the operator told? Pure, so the cases are
// tested (escrow_restore.test.mjs).
//   source 'session': the bytes this page escrowed; refused only when the
//     Echo now connected is not the one they were read from.
//   source 'file': the controller's record decides (em_escrow.check). match
//     writes; foreign is refused with no override (Wil 2026-12-11) — `dd` from
//     TWRP stays for someone sure of an odd case. With no record, a header
//     that does not match the partition is refused, one that does is asked.
// -> { write, confirm: text to ask or null, refuse: text or null }
function decideRestore(i) {
  const four = s => (s ? s.slice(-4).toUpperCase() : null);
  const dev = four(i.deviceSerial);
  const isMtd = typeof i.target === 'string' && i.target.startsWith('/dev/mtd');
  const byHand = isMtd
    ? `\n\nIf you are certain, write it by hand over Mode-3 ADB with the MTD helper:\n`
      + `  /data/local/tmp/em_mtd --mtd-write boot_<a|b> <the .img>`
    : `\n\nIf you are certain, it can be written by hand from a TWRP shell:\n`
      + `  dd if=<the .img> of=${i.target || '<boot partition>'}`;
  if (i.source === 'session') {
    if (i.sessionSerial && i.deviceSerial && i.sessionSerial !== i.deviceSerial) {
      return { write: false, confirm: null,
        refuse: `The image this page escrowed came from Echo ${four(i.sessionSerial)}, and the `
          + `Echo connected now is ${dev}. Nothing has been written. Connect `
          + `${four(i.sessionSerial)}, or choose this Echo's own file.` };
    }
    return { write: true, confirm: null, refuse: null };
  }
  const verdict = i.check && i.check.verdict;
  const owner = i.check && i.check.owner;
  if (verdict === 'match') return { write: true, confirm: null, refuse: null };
  if (verdict === 'foreign') {
    return { write: false, confirm: null,
      refuse: `That file was not escrowed from Echo ${dev}`
        + (owner ? `; this controller escrowed it from Echo ${owner}.` : '.')
        + ` Nothing has been written. Choose the file whose name carries ${dev}.` + byHand };
  }
  if (i.fileShape && i.partShape && !sameBootShape(i.fileShape, i.partShape)) {
    return { write: false, confirm: null,
      refuse: 'That image was made for a different board: its kernel address, page size or '
        + `bootopt differ from what is on ${i.target || 'the boot partition'} now. `
        + 'Nothing has been written.' + byHand };
  }
  return { write: false, refuse: null,
    confirm: `This controller has no record of escrowing that file from Echo ${dev || '(serial unreadable)'}`
      + (owner ? `. It escrowed the same bytes from Echo ${owner}, which is right for this `
               + 'Echo only if both are the same model on the same FireOS build' : '')
      + '. ' + (i.partShape ? 'Its header matches this Echo\'s boot partition. '
                            : 'The boot partition\'s header could not be read to compare. ')
      + 'The wrong image can leave the Echo unable to start. Write it?' };
}

// The emOS USB console, over Web Serial.
//
// NOT EXERCISED ON HARDWARE — written from what emos/README.md records rather
// than from a run.
//
// Two rules, both from the same evening:
//   ECHO OFF FIRST. A port opened with default termios has ECHO on, so
//   everything the device sends is echoed straight back into its own input.
//   The shell executes its own prompt and every command returns 127. It looks
//   alive, echoes what you type, and runs nothing. There is no stty here to
//   remind anyone, which is exactly why it belongs in the client.
//   NEVER PUSH BULK DATA. This kernel logs one line per byte on ttyGS0.
class _EmosConsole {
  constructor(port, log) {
    this.port = port;
    this.log = log || (() => {});
    this.reader = port.readable.getReader();
    this.writer = port.writable.getWriter();
    this.buf = '';
    this._pump();
  }

  async _pump() {
    const dec = new TextDecoder();
    try {
      for (;;) {
        const { value, done } = await this.reader.read();
        if (done) break;
        this.buf += dec.decode(value, { stream: true });
      }
    } catch { /* the port went away; run() reports it as a timeout */ }
  }

  async _send(line) {
    await this.writer.write(new TextEncoder().encode(line + '\n'));
  }

  async disableEcho() {
    // `stty -echo` is the fix, and it has to go first — including before
    // anything that reads output, since until it lands every reply is
    // interleaved with the device's echo of the request.
    await this._send('stty -echo');
    await new Promise(r => setTimeout(r, 400));
    this.buf = '';
  }

  // Commands are kept SHORT deliberately: the device's own echo garbles long
  // ones into a 127, which is the second half of the same trap.
  async run(cmd, timeoutMs = 15000) {
    const id   = Math.random().toString(36).slice(2, 8);
    const mark = `__EM${id}__`;
    this.buf = '';
    // The marker is ASSEMBLED ON THE DEVICE, so it cannot appear in the
    // shell's echo of this very command. Sending `echo __EMxxx__` looks
    // obvious and is the bug: with echo on, the marker arrives in the echo
    // before the command has run, indexOf finds it immediately, and run()
    // returns the text of its own request as the answer. That is exactly what
    // happened on 2026-09-06 — `uname -a` "answered" with "uname -a; echo ",
    // and the os-release check then received the text of the os-release
    // command and reported the device was not emOS. It was; the console was
    // reading itself.
    //
    // disableEcho() is still sent first and still preferred, but it depends on
    // stty being present and on the shell being up, and neither is something
    // this can afford to assume. Splitting the marker makes run() correct
    // whether echo is on or off, which is the property worth having.
    // TWO markers, so the echo can be discarded by POSITION rather than by
    // recognising it. Everything before the start marker is the console
    // repeating the request back; everything between them is the answer.
    //
    // Matching the echo textually does not work: the terminal wraps at 80
    // columns, so the request arrives split across lines and no single line
    // contains the command. That left the request interleaved through the
    // transcript at exactly the moment someone needs to read it (2026-09-06).
    const start = `__EM${id}S__`;
    await this._send(
      `__a=__EM; __b=${id}S__; echo "$__a$__b"; ${cmd}; __b=${id}__; echo "$__a$__b"`);
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      const i = this.buf.indexOf(mark);
      if (i >= 0) {
        let out = this.buf.slice(0, i);
        const j = out.lastIndexOf(start);
        if (j >= 0) out = out.slice(j + start.length);
        return out.replace(/^\r?\n/, '');
      }
      await new Promise(r => setTimeout(r, 100));
    }
    // A console sitting at emOS's password gate swallows everything sent to
    // it, so every command times out and the generic message above points the
    // operator at the boot, the flash and the image — at everything except a
    // login. That cost an evening on 2026-09-09, on a device re-provisioned
    // out of a fleet that had a console password set.
    //
    // The install step now clears that record, so the wizard should not meet
    // this. It is still worth naming, because the wizard is not the only way
    // to reach a console and a device we did NOT provision can be sitting at
    // one. Reporting the cause is cheap; guessing at it is not.
    if (this.buf.includes('emOS console password:')) {
      throw new Error('The console is asking for a password, so it never ran '
        + `"${cmd}". This device is running emOS with a console password set `
        + '— log in over the serial port by hand, or clear '
        + '/data/local/etc/echomuse/console.pw from TWRP. It is re-applied '
        + 'from the controller config when the device next connects.');
    }
    // A bare timeout is where operators get stuck: three different faults
    // produce it and the message points at none of them. Report what the port
    // sent — that is the diagnostic — then the causes in the order they are
    // worth checking.
    //
    // It deliberately does NOT offer the escrow restore. This step has already
    // rebooted the device out of TWRP, so there is no ADB and the Restore
    // control is disabled; naming a recovery the operator cannot reach is the
    // same dead end as naming none.
    throw new Error(`The console did not answer "${cmd}" within `
      + `${Math.round(timeoutMs / 1000)}s`
      + (this.buf.trim()
          ? `. Last output from the port: "${this.buf.trim().slice(-200)}"`
          : ', and the port sent nothing at all.')
      + '\n\nMost likely, in order:\n'
      + '  1. The wrong serial port was picked — click Connect Console again '
      + 'and choose a different one.\n'
      + '  2. The device is still booting — wait for the ring to settle, then '
      + 'retry.\n'
      + '  3. emOS never started — a single segment orbiting a full blue ring '
      + 'for more than a minute.\n\n'
      + 'For 3, get the device into TWRP: unplug, hold mute or + (volume up), '
      + 'and plug back in with it held until the ring changes. From there, run '
      + 'this wizard again, or restore stock FireOS following R0rt1z2\'s XDA '
      + 'thread.');
  }

  async close() {
    try { this.reader.releaseLock(); } catch {}
    try { this.writer.releaseLock(); } catch {}
    try { await this.port.close(); } catch {}
  }
}

// Which flow the wizard runs.
//
// emOS only, from 2026-11-15: the picker is gone and `?flow=fireos` is the one
// way into the FireOS flow, for support, until its code is removed. The
// history below is why there was a picker at all.
//
// Until then emOS was the default and FireOS was offered beside it, on the
// wizard's first step only (Wil's call, 2026-09-07). The earlier version hid FireOS behind
// `?flow=fireos` on the grounds that offering a choice would ask the user to
// decide something they had no basis for. The answer to that is to GIVE them
// the basis rather than to withhold the choice, so both options carry the
// thing that actually separates them.
//
// Why emOS is the default rather than the safer-sounding incumbent: on FireOS
// we share the audio path with Amazon's stack permanently and cannot stop —
// evicting the HAL crash-loops `system_server` and takes WiFi with it — which
// is why the jack faults there are worked around on a 30s reconciler rather
// than fixed. emOS has neither the HAL nor the faults. What it does have is
// far less field evidence, and a way back that costs the user their `/data`.
//
// `?flow=fireos` still works and still wins, so a support answer can put
// somebody on a known path without talking them through a control.
function _wizardFlow() {
  try {
    const want = new URLSearchParams(window.location.search).get('flow');
    if (want === 'fireos') return 'fireos';
  } catch { /* no location in a test harness; take the default */ }
  return 'emos';
}

function ProvisionWizard({ token, onClose, knownDevices }) {
  // State rather than a ref, but frozen the moment anything has run — see
  // `flowLocked` below. The two flows have different step COUNTS, so switching
  // one mid-run would renumber the steps under a wizard that has already done
  // some of them, which is what the ref was protecting against.
  const [flow] = useState(_wizardFlow);
  // Factory reset at Connect to TWRP (runWipeData), emOS flow only. Off unless
  // ticked, never remembered between runs, and locked with the flow once
  // anything has run.
  const [wipeData, setWipeData] = useState(false);
  const isEmos = flow === 'emos';
  const STEPS = isEmos ? _EMOS_STEPS : _WIZARD_STEPS;
  const STEP_MODE = isEmos ? _EMOS_STEP_MODE : _STEP_MODE;
  const CONNECT = isEmos ? _EMOS_CONNECT_STEPS : CONNECT_STEPS;
  const [step, setStep]         = useState(0);
  const [stepState, setStepState] = useState(STEPS.map(() => 'pending'));
  const [log, setLog]           = useState([]);
  const [running, setRunning]   = useState(false);
  // The ADB handle is held twice: `adb` renders, `adbRef` is read from async
  // code. A step runner connects and calls setAdb() inside one async callback,
  // so everything after it in that callback still closes over the RENDER-time
  // value — null on a fresh page load. That is why the diagnostics capture in
  // runStep's catch reported "No ADB connection" on step 1 while connected and
  // authenticated, losing the download for the step where an unfamiliar device
  // is most likely to fail (#517, #87). Set through this wrapper, never
  // _setAdb, so the two cannot diverge.
  const [adb, _setAdb]          = useState(null);
  const adbRef                  = useRef(null);
  const setAdb = c => { adbRef.current = c; _setAdb(c); };
  const [magiskFile, setMagiskFile] = useState(null);
  // Step 3 on FireOS: set when f1r30s.zip is missing from the device, so the
  // failure panel offers a picker; the file is pushed on the retry.
  const [needF1r30s, setNeedF1r30s] = useState(false);
  const [f1r30sFile, setF1r30sFile] = useState(null);
  // The failed step's own message, shown in the failure panel. Until this
  // existed the reason was only in the transcript below the fold.
  const [stepError, setStepError] = useState('');
  const [binaryFile, setBinaryFile] = useState(null);
  // emOS flow. `emosRef` is the escrowed boot image — the build input
  // and the undo — held in the page for the length of the wizard; the copy
  // that matters is the one downloaded to the operator's disk at step 2.
  const [emosRef, setEmosRef]       = useState(null);
  const [emosTarget, setEmosTarget] = useState(null);
  // Which slot keeps stock and which one emOS goes in — see chooseBootSlots.
  const [emosPlan, setEmosPlan]     = useState(null);
  const [emosImage, setEmosImage]   = useState(null);
  // Holds the operator's own copy of the escrowed image when this session no
  // longer has one — a page reload loses emosRef, which is exactly when the
  // restore is needed. See restoreEscrowedBoot.
  const [restoreFile, setRestoreFile] = useState(null);
  // A successful restore ENDS the run. It undoes the partition write every
  // later step depends on, and the wizard cannot step backwards, so carrying
  // on would provision on top of a stock boot image (tested 2026-09-18: a
  // FireOS run restored at Magisk sat on step 4 as if Patch Boot had held).
  const [restored, setRestored] = useState(false);
  // The serial read at step 1. Step 9 needs it to ask whether THIS
  // device has connected, rather than inferring it from the device list
  // having grown.
  const [provSerial, setProvSerial] = useState('');
  // Which Echo the detect step found (_echoBoard): the build needs it.
  const [provBoard, setProvBoard] = useState('');
  // True when an SLC NAND board (crumpet) connected directly over Mode-3
  // FireOS Root-ADB: no TWRP reboot is needed, and boot/misc writes go through
  // init32's MTD/BCB helper (/data/local/tmp/em_mtd).
  const crumpetDirectRef = useRef(false);
  const [initFile, setInitFile]     = useState(null);
  const [emosConsole, setEmosConsole] = useState(null);
  // After a filtered serial picker was cancelled, the next one lists every
  // port (serialPickerOptions).
  const serialShowAll = useRef(false);
  const [wifiSsid, setWifiSsid] = useState('');
  const [wifiPsk, setWifiPsk]   = useState('');
  const [wifiNetworks, setWifiNetworks] = useState([]);
  const [duplicateDeviceId, setDuplicateDeviceId] = useState(null);
  // The device_id the operator chose to re-provision without deleting. A ref
  // rather than state: step 0 reads it from an async closure that captured an
  // earlier render, and nothing renders from it.
  const keepRecordRef = useRef(null);
  const [progress, setProgress] = useState(null);
  const [latestRelease, setLatestRelease] = useState(null);
  const [checkingRelease, setCheckingRelease] = useState(false);
  const [diagnostics, setDiagnostics] = useState(null);
  const [waiting, setWaiting] = useState(false);
  const logRef = useRef(null);
  // Bumped whenever the step in flight is abandoned — by the cable being
  // pulled, or by the operator cancelling. A step that later settles compares
  // this against the value it captured and drops its result on the floor
  // rather than marking a step done that nobody is waiting on any more.
  const stepEpoch = useRef(0);
  // Set immediately before a teardown WE asked for. Four steps end by rebooting
  // the device, which drops USB, and without this the disconnect listener races
  // the rest of the step: observed on a real run, Connect Device succeeded, the
  // event landed while `running` was still true, and a step that had just
  // worked was marked failed with "the step was abandoned".
  const expectDisconnect = useRef(false);

  // Errors thrown by an in-flight transfer when the device goes away. These
  // race the disconnect event and can arrive first, in which case the catch in
  // runStep would report a WebUSB internal as though it were a provisioning
  // failure and then go and probe the absent device for diagnostics.
  const _isDisconnectError = (e) =>
    /disconnect|transferOut|transferIn|NetworkError|device was lost/i.test(
      e?.message || '');

  function addLog(msg, type = 'info') {
    // 200 lines truncated a normal successful run — the transcript above the
    // fold is exactly the part you need when a late step fails for an early
    // reason, and it was being thrown away. A whole provision is ~300 lines,
    // so this holds several runs' worth; it is text in memory, not a cost
    // worth optimising.
    setLog(l => [...l, { msg, type }].slice(-5000));
    setTimeout(() => { if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight; }, 30);
  }
  function markStep(i, st) { setStepState(s => { const n = [...s]; n[i] = st; return n; }); }

  // Pre-run options (the wipe toggle) can be set only while the wizard has
  // done nothing: on step 0, not running, every step still pending, and no
  // device attached.
  const flowLocked = running || step !== 0 || !!adb
                  || stepState.some(s => s !== 'pending');

  // Abandon whatever step is in flight.
  //
  // The ADB calls a step awaits do NOT reliably reject when the device goes
  // away: `shell` waits on a stream reader that simply never produces, so the
  // step neither resolves nor throws. `running` stays true, every button here
  // is gated on `!running`, and the wizard sits there looking busy with no
  // Retry, no Reconnect and no way out but reloading the page and losing the
  // transcript. Observed by pulling the cable during Configure WiFi.
  //
  // A timeout on `shell` would be the wrong instrument: waitForFramework
  // budgets ten minutes and `twrp install` takes thirty seconds or more, so
  // any timeout loose enough to be safe is too loose to be useful.
  // `idx` defaults to the step on screen, which is what the disconnect listener
  // wants. runStep passes its own index explicitly: the two are the same in
  // practice, but the caller that knows should say so rather than rely on it.
  function abandonStep(reason, idx = step) {
    stepEpoch.current++;
    setRunning(false);
    setWaiting(false);
    markStep(idx, 'error');
    addLog(reason, 'error');
  }

  // The browser knows the cable was pulled; nothing was listening.
  //
  // Matched on serial so unplugging an unrelated USB device does not abort a
  // provision. When either serial is unavailable the event is treated as ours:
  // a spurious abort costs a Retry, and a missed one costs the hang above.
  useEffect(() => {
    if (!navigator.usb) return;
    const onDisconnect = (e) => {
      if (expectDisconnect.current) {
        // A reboot we asked for. Consumed rather than left set, so the next
        // unexpected disconnect is still reported.
        expectDisconnect.current = false;
        return;
      }
      if (!adb && !running) return;
      const theirs = adb?.serial && e.device?.serialNumber
                   && e.device.serialNumber !== adb.serial;
      if (theirs) return;
      setAdb(null);
      if (running) {
        abandonStep('Device disconnected. The step was abandoned — reconnect and retry.');
      } else {
        addLog('Device disconnected.', 'warn');
      }
    };
    navigator.usb.addEventListener('disconnect', onDisconnect);
    return () => navigator.usb.removeEventListener('disconnect', onDisconnect);
  }, [adb, running, step]);

  // What to ask the device when a step fails (#87).
  //
  // Diagnosing #79 and #82 each took several rounds of asking the reporter to
  // run `getprop` and `wpa_cli` by hand, and by the time they answered the
  // device had usually been retried or rebooted, so the state at the moment of
  // failure was gone. This collects it while it is still true.
  //
  // Everything here is READ-ONLY and cheap. It runs on a device that has just
  // failed something, which is the worst moment to be issuing commands that
  // change anything, and it must not turn one failure into two.
  //
  // The keys must match `_PROVISION_PROBES` in em_support.py, which drops any
  // name it does not recognise — a probe added here and not there collects
  // output that is silently discarded. `tests/test_support.py` pins the pair.
  //
  // Sent RAW. The controller does the redaction, because those rules and their
  // tests live in em_support.py and a second copy here would drift from them
  // without anyone noticing until a file carried an SSID.
  const _PROVISION_PROBES = {
    props:         'getprop',
    root:          'su -c id 2>&1',
    selinux:       'getenforce 2>&1',
    // The two distinct shapes a too-early `pm` produces, which is what the
    // retry path keys off — worth capturing verbatim rather than as a verdict.
    pm_ready:      'pm path android 2>&1',
    storage:       'df /data 2>&1',
    wpa_status:    "su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 status' 2>&1",
    wpa_scan:      "su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 scan_results' 2>&1",
    wpa_caps:      "su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 get_capability key_mgmt' 2>&1",
    services:      'getprop | grep init.svc',
    processes:     "ps | grep -E 'wpa_supplicant|SmartHomeWifid' | grep -v grep",
    // Answers "did the package steps achieve anything", which is the case
    // that reports success having done nothing. It is also the exact question
    // #91 had to be asked by hand.
    packages:      "pm list packages 2>&1 | grep -i amazon",
    data_property: 'ls /data/property 2>&1',
    // TWRP steps only, and harmless elsewhere: which partition the boot image
    // write would have gone to.
    boot_target:   'readlink -f /dev/block/other-boot 2>&1',
  };

  // The emOS serial steps have no ADB, so they ask over the console instead.
  // net.log is the only place the supplicant and the DHCP client write, and
  // "associated, still no address" (#767) cannot be told apart from a wrong
  // password without it. The ntpd line repeats every nine minutes for as long
  // as the device has no time server and would fill the tail.
  const _EMOS_PROBES = {
    net_log:       "grep -v '^ntpd: timed out' /run/net.log | tail -n 200",
  };

  async function collectProvisionDiagnostics(run, probeList, stepIdx, err) {
    const probes = {};
    for (const [name, cmd] of Object.entries(probeList)) {
      try {
        // Bounded per probe. The device has just failed something and may be
        // half gone; without this, one unanswered command hangs the whole
        // collection and the operator gets nothing at all.
        probes[name] = await Promise.race([
          run(cmd),
          new Promise((_, rej) => setTimeout(() => rej(new Error('timeout')), 8000)),
        ]);
      } catch (e) {
        probes[name] = `<probe failed: ${e.message}>`;
      }
    }
    return API.post('/api/provision/diagnostics', {
      step:  STEPS[stepIdx]?.id || String(stepIdx),
      error: err?.message || '',
      probes,
      transcript: log.map(l => l.msg),
      selected_ssid: wifiSsid || null,
    });
  }

  async function captureDiagnostics(stepIdx, err) {
    // adbRef, not adb: this runs from runStep's catch, in the same async
    // callback that connected.
    const c = adbRef.current;
    // On the emOS serial steps adbd is gone and the console is the only way
    // in. Decided by the step, not by whether an ADB handle is still held: a
    // stale one would spend 8s per probe timing out and never ask the console.
    const con = (isEmos && _EMOS_SERIAL_STEPS.has(stepIdx)) ? emosConsole : null;
    if (!con && !c) {
      // No connection means no probes, and a button that downloads a file
      // containing nothing but the error would be worse than no button.
      addLog('No ADB connection, so device state could not be captured.', 'warn');
      return;
    }
    addLog('Capturing device state for diagnostics…');
    try {
      setDiagnostics(con
        ? await collectProvisionDiagnostics(cmd => con.run(cmd, 8000), _EMOS_PROBES, stepIdx, err)
        : await collectProvisionDiagnostics(cmd => c.shell(cmd), _PROVISION_PROBES, stepIdx, err));
      addLog('Device state captured — "Download diagnostics" below.', 'ok');
    } catch (e) {
      // Never let the diagnostic path bury the real failure.
      addLog(`Could not capture device state: ${e.error || e.message}`, 'warn');
    }
  }

  function downloadDiagnostics() {
    const blob = new Blob([JSON.stringify(diagnostics, null, 2)],
                          { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `echomuse-provision-${new Date().toISOString().slice(0,19).replace(/[:T]/g,'')}.json`;
    a.click();
    URL.revokeObjectURL(url);
  }

  async function doCheckRelease() {
    setCheckingRelease(true);
    try {
      // Same force-check route as the dashboard's Updates tab — bypasses
      // the 60s in-memory cache and the (default 1h) DB cache that
      // /api/provision/latest_binary's underlying _get_cached_release()
      // would otherwise silently serve stale. This doesn't change what
      // "Install latest from GitHub" actually installs (that still goes
      // through the cache, now freshly populated by this call) — it just
      // shows the available version before committing to the install.
      const rel = await API.post('/api/releases/check', {});
      setLatestRelease(rel);
      addLog(`Latest GitHub release: ${rel.version}`, 'ok');
    } catch (e) {
      addLog(`Release check failed: ${e.error || e.message || 'unknown error'}`, 'error');
    }
    setCheckingRelease(false);
  }

  // ── Step runners ──

  // The FireOS build, read off /system rather than from the running props.
  //
  // In recovery every getprop answers with the RECOVERY ramdisk's values, so
  // the firmware identity the connect step prints is TWRP's own and the
  // untested-build check compares against the wrong string entirely. The real
  // answer is in /system/build.prop, which is where those properties come from
  // on a normal boot — verified 2026-09-06 on 3611NF in TWRP, returning the
  // same fingerprint 0C95 reports from a running Android.
  //
  // It matters most in the emOS flow, which is the one that runs entirely in
  // recovery: emOS mounts this build's /system at runtime for bionic and
  // tinyalsa, so the build that actually matters IS the one on that partition,
  // and reading it there is more direct than inferring it from a boot we no
  // longer perform.
  //
  // Resolved by NAME and by slot, never as p13 — the project rule, and the
  // by-name glob matches TWO directories on this device, so it is iterated
  // rather than passed to readlink, which takes a single argument and prints
  // nothing when given two.
  //
  // Read-only, and it leaves the mount table as it found it. Nothing in either
  // flow touches /system while provisioning, so this is safe — but a failure
  // is a WARNING and never a refusal: a device whose /system will not mount is
  // worth saying so about, not worth blocking a provision over.
  // The shell half, kept separate so a test can read it without a device.
  // Both faults it guards are SILENT on hardware: the wizard warns that the
  // build is unknown and carries on, which looks like a quirk of one unit.
  function _sysreadScript() {
    return (
      'SLOT=$(getprop ro.boot.slot_suffix); S=""; '
      // BOTH by-name directories. amonet v2 has only the short one, so
      // globbing the long path alone left S empty and this function returned
      // null on every v2 device — the FireOS build, the Android release and
      // the device identity were unreadable, not merely missing on one unit
      // (#517). Same assumption #513 fixed in classifyBootTarget's probe.
      + 'for d in /dev/block/platform/*/by-name /dev/block/by-name; do '
      + '  for n in "system$SLOT" system_a system; do '
      + '    [ -z "$S" ] && [ -e "$d/$n" ] && S=$(readlink -f "$d/$n"); done; done; '
      + 'echo "NODE=$S"; '
      + '[ -z "$S" ] && exit 0; '
      // Mounted on a PRIVATE directory, never on /system. TWRP 3.7 (amonet v2)
      // makes /system a symlink to /system_root/system, which does not exist
      // until system_root is mounted, so `mount ... /system` failed with "No
      // such file or directory" and the read found nothing — measured on the
      // spare 2026-09-17. It still printed the sentinel, so every v2 device
      // read as "build unknown" and the release and board checks skipped. If
      // the partition is already mounted somewhere, read it there.
      + 'M=$(mount | sed -n "s|^$S on \\([^ ]*\\) .*|\\1|p" | sed -n 1p); OWN=""; '
      + 'if [ -z "$M" ]; then M=/tmp/em_sysread; mkdir -p "$M"; OWN=1; '
      + '  mount -o ro "$S" "$M" 2>&1 || echo "MOUNTFAIL"; fi; '
      + 'echo "MNT=$M"; '
      // FireOS 6 is system-as-root: the tree sits in a /system directory
      // INSIDE the partition, so the file is at <mount>/system/build.prop.
      // FireOS 5 keeps it at the root. Prefer the nested one where it exists —
      // emOS's init resolves the same layout the same way (emos/init/init.c).
      + 'B="$M/build.prop"; '
      + '[ -f "$M/system/build.prop" ] && B="$M/system/build.prop"; '
      + 'echo "PROP=$B"; '
      + 'grep -E "^ro\\.(build\\.version\\.(name|incremental|release)|product\\.(model|name))=" '
      + '  "$B" 2>/dev/null; '
      + '[ -n "$OWN" ] && { umount "$M" 2>/dev/null; rmdir "$M" 2>/dev/null; }; '
      + 'echo _SYSREAD_OK');
  }

  async function readFireosBuild(c) {
    const out = await c.shell(_sysreadScript());
    if (!out.includes('_SYSREAD_OK')) return null;
    const pick = k => ((out.match(new RegExp('^' + k + '=(.+)$', 'm')) || [])[1] || '').trim();
    const build = pick('ro\\.build\\.version\\.incremental');
    if (!build) {
      // Say what the read saw, so a transcript names the cause instead of
      // "unknown" — the failure this replaced looked like a quirk of one unit.
      addLog('  /system read: ' + out.split('\n')
        .filter(l => /^(NODE|MNT|PROP)=|MOUNTFAIL|mount:/.test(l)).join(' | '), 'warn');
    }
    return build ? {
      build,
      name:  pick('ro\\.build\\.version\\.name'),
      // The ANDROID release of the build on /system. In recovery the running
      // getprop is TWRP's: v1's TWRP happens to say 5.1.1, which made the
      // FireOS 5 check pass by accident, and v2's TWRP 3.7 says something
      // newer and would be refused as a wrong device. See _unlockVerdict.
      release: pick('ro\\.build\\.version\\.release'),
      // The DEVICE's identity, not the recovery's. TWRP answers ro.product.*
      // with its own strings ("Echo Dot 2nd Gen" / "omni_biscuit"), which pass
      // the board check by containing "biscuit" — true, but it is TWRP being
      // recognised rather than the board. /system carries the real pair
      // (AEOBC / csm_biscuit), so in recovery the check tests the device.
      model: pick('ro\\.product\\.model'),
      pname: pick('ro\\.product\\.name'),
    } : null;
  }

  async function runConnectAndroid() {
    // requestDevice() handles USB open + ADB auth in one call.
    const c = await _ADB.Client.requestDevice(addLog);
    c._log = msg => addLog(`  adb: ${msg}`);
    setAdb(c);
    let model     = await c.shell('getprop ro.product.model');
    const release = await c.shell('getprop ro.build.version.release');
    let name      = await c.shell('getprop ro.product.name');
    const serial  = await c.shell('getprop ro.serialno') || await c.shell('getprop ro.boot.serialno');
    let fwBuild = await c.shell('getprop ro.build.version.incremental');
    let fwName  = await c.shell('getprop ro.build.version.name');
    // TWRP answers every getprop above and reports Android 5.1.1 itself, so
    // none of them can tell recovery from FireOS — this step ran to completion
    // against a device sitting in TWRP, printed "FireOS 5 confirmed", warned
    // about an untested firmware it had read off the RECOVERY ramdisk, and
    // rebooted to recovery from recovery (Wil, 2026-09-06). Harmless, and a
    // step that verified nothing while claiming otherwise. The banner is the
    // only thing here that distinguishes the two.
    //
    // Tolerated rather than refused: arriving already in TWRP is the normal
    // state on a retry, the device identification below works identically
    // there, and the only thing this step does afterwards is a reboot that is
    // already unnecessary.
    const inRecovery = _bannerMode(c.banner) === 'twrp';
    if (serial) setProvSerial(serial);
    addLog(`Model: ${model || '(unknown)'}  Build: Android ${release}  Codename: ${name || '(unknown)'}  Serial: ${serial || '(unknown)'}`);
    // In recovery the release that matters is /system's, not TWRP's; unknown
    // stays '' so the checks below skip it rather than guess.
    let effRelease = release;
    if (inRecovery) {
      addLog('Device is already in TWRP recovery — reading the FireOS build off '
           + '/system, since every property above is the recovery ramdisk\'s.');
      const sys = await readFireosBuild(c);
      effRelease = (sys && sys.release) || '';
      if (sys) {
        fwBuild = sys.build; fwName = sys.name;
        if (sys.model) model = sys.model;
        if (sys.pname) name  = sys.pname;
        addLog(`Firmware: ${fwName || '(unknown)'}  ${fwBuild}  (from /system)`);
        addLog(`Device identity from /system: ${model || '?'} / ${name || '?'}`);
      } else {
        fwBuild = ''; fwName = '';
        addLog('Could not read /system/build.prop, so the FireOS build is '
             + 'unknown — continuing.', 'warn');
      }
    } else {
      addLog(`Firmware: ${fwName || '(unknown)'}  ${fwBuild || ''}`);
    }
    // amonet v2.0.0 — see _unlockVerdict. lk_a and the TWRP version can only
    // be read in recovery (lk_a needs root); in Android the release is the
    // evidence, and a v2 device that boots Android is necessarily on FireOS 6.
    let lk = '', twrp = '';
    if (inRecovery) {
      const u = await c.shell(
        'P=""; for u in /sys/block/mmcblk0/mmcblk0p*/uevent; do '
        + 'grep -qx "PARTNAME=lk_a" "$u" 2>/dev/null && { d=${u%/uevent}; P="/dev/block/${d##*/}"; }; done; '
        + 'echo "LKDEV=$P"; '
        + 'echo "TWRP=$(getprop ro.twrp.version)"; '
        + 'echo "TWRPLOG=$(grep -m1 -o \'Starting TWRP [0-9][^ ]*\' /tmp/recovery.log 2>/dev/null)"; '
        + 'echo _UNLOCKCHK');
      if (u.includes('_UNLOCKCHK')) {
        const pick = k => ((u.match(new RegExp('^' + k + '=(.*)$', 'm')) || [])[1] || '').trim();
        // lk_a's first eight bytes are pulled and decoded in the browser, the
        // way the emOS donor check reads them: TWRP 3.2.3's BusyBox od has no
        // -A, so no `od` may run on the device here (#903).
        const lkDev = pick('LKDEV');
        // Nothing but a partition node may reach the `dd` shell line.
        if (/^\/dev\/block\/mmcblk0p\d+$/.test(lkDev)) {
          await c.shell(`dd if=${lkDev} of=/tmp/em_lk.bin bs=8 count=1 2>/dev/null`);
          const e = await c.pull('/tmp/em_lk.bin');
          await c.shell('rm -f /tmp/em_lk.bin');
          // pull() is `cat`, so a failed dd comes back as error text; keep
          // only bytes that open with the MTK image magic.
          const h = e && e.length >= 8
            ? [...e.subarray(0, 8)].map(b => b.toString(16).padStart(2, '0')).join('') : '';
          if (h.startsWith('88168858')) lk = h;
        }
        twrp = pick('TWRP') || pick('TWRPLOG').replace(/^Starting TWRP /, '');
      }
      addLog(`Unlock check: TWRP ${twrp || 'unknown'}, lk_a ${lk || 'unreadable'}`);
    }
    // A v2 device is refused by the FireOS flow and ACCEPTED by the emOS one,
    // and that split is the point rather than a loosening.
    //
    // amonet-biscuit v2.0.0 writes a newer preloader, LK and TrustZone, and
    // FireOS 5 does not boot on them — so the FireOS flow, which patches and
    // boots the device's own Android 5, still cannot work and still refuses.
    //
    // What changed is emOS. It ran on FireOS 5's 64-bit kernel only, which is
    // why this used to say "emOS included"; it now also runs on FireOS 6's
    // 32-bit kernel, which is the only FireOS v2 boots. So refusing a v2 device
    // here would refuse exactly the devices emOS newly supports, and the
    // escrow-build-flash sequence the emOS flow runs is not FireOS-5-specific at
    // any step: it reads the device's own boot image, rebuilds it with an init
    // matching that image's kernel, and writes it back.
    const board = _echoBoard(model, name);
    setProvBoard(board);
    // Radar runs emOS only: FireOS 6 on it is Amazon's headless build, which
    // EchoMuse does not drive. Its one unlock (amonet-radar) has none of
    // amonet-biscuit's generations, so _unlockVerdict is biscuit's alone.
    // The donut likewise: its FireOS 6 is the same headless build, and its
    // unlock (kaeru) leaves no amonet LK to read.
    const emosOnly = {
      radar: 'an Echo 2nd gen (radar)',
      donut: 'an Echo Dot 3rd gen (donut)',
      crumpet: 'an Echo Dot 3rd gen Refresh (crumpet)',
    };
    if (emosOnly[board] && !isEmos) {
      expectDisconnect.current = true;
      try { await c.close(); } catch {}
      setAdb(null);
      throw new Error(`This is ${emosOnly[board]}, which EchoMuse supports on emOS only. `
        + 'Nothing has been written. Use the emOS flow.');
    }
    const unlock = emosOnly[board] ? { v2: false, evidence: [] }
                                     : _unlockVerdict({ release: effRelease, lk, twrp });
    if (unlock.v2 && !isEmos) {
      expectDisconnect.current = true;
      try { await c.close(); } catch {}
      setAdb(null);
      throw new Error(
        `This Echo was unlocked with amonet-biscuit v2.0.0 or later (${unlock.evidence.join('; ')}). `
        + 'v2.0.0 replaces the Echo\'s bootloaders and FireOS 5 does not boot on them, so the '
        + 'FireOS flow cannot work on this device — nothing has been written. Use the emOS flow '
        + 'instead, which runs on the FireOS 6 kernel this device has. Do not try to go back by '
        + 'flashing FireOS 5 or an older amonet: that means writing bootloaders by hand, which is '
        + 'how an Echo gets hard-bricked. See the warning at the top of docs/rooting.md.');
    }
    if (unlock.v2) {
      // The boot partition is about to be rewritten, and the escrow two steps
      // away is what makes that reversible — so it is named here, while the
      // operator can still stop. That is a recovery instruction and stays.
      // What was removed was the sentence after it claiming no v2 device had
      // ever run this wizard, which was written when that was true and kept
      // asserting it to every operator afterwards.
      addLog(`Unlocked with amonet-biscuit v2.0.0 or later `
           + `(${unlock.evidence.join('; ')}) — expecting FireOS 6 in both slots. `
           + `The Escrow Boot Image step checks that before anything is written.`, 'warn');
      addLog('The Escrow Boot Image step is the way back — keep that file.', 'warn');
    }
    // Which releases each flow can work with. FireOS 6 is Android 7.1, and there
    // is no FireOS on this board reporting 6.x, so the emOS flow accepts 5 and 7
    // by name rather than "not 5" — an unexpected release is still a wrong
    // device, and the point of this check is to catch that before anything is
    // written.
    const okRelease = isEmos ? ['5.', '7.'] : ['5.'];
    if ((!inRecovery || effRelease)
        && !okRelease.some(p => effRelease.startsWith(p))) {
      throw new Error(
        `Expected ${isEmos ? 'FireOS 5 or 6 (Android 5.x or 7.x)' : 'FireOS 5 (Android 5.x)'}`
        + `, got Android ${effRelease}. Wrong device?`);
    }
    // Both flows REFUSE a board they do not recognise. emOS replaces the
    // userspace and mounts /system at runtime for bionic and tinyalsa; the
    // FireOS flow patches the boot image with biscuit's assumptions. On an
    // unrecognised board either one fails after the boot partition has been
    // written. The FireOS flow used to warn and carry on, and its release
    // check is skipped when TWRP cannot read /system, so a Dot 3 in recovery
    // reached the patch.
    if (board === 'donut') {
      addLog('Echo Dot 3rd gen (donut): expecting FireOS 6 in both slots. The Escrow Boot Image '
           + 'step checks that before anything is written, and is the way back — keep that file.', 'warn');
    }
    if (board === 'radar') {
      addLog('Echo 2nd gen (radar): expecting FireOS 6 in both slots. The Escrow Boot Image '
           + 'step checks that before anything is written, and is the way back — keep that file.', 'warn');
    }
    if (board === 'crumpet') {
      addLog('Echo Dot 3rd gen Refresh (crumpet, SLC NAND): installing directly from Mode-3 '
           + 'FireOS Root-ADB onto the inactive boot slot (keeping Mode-3 intact as fallback).', 'warn');
    }
    if (!board) {
      expectDisconnect.current = true;
      try { await c.close(); } catch {}
      setAdb(null);
      throw new Error(
        `This does not look like an Echo Dot 2nd gen, an Echo 2nd gen or an Echo Dot `
        + `3rd gen (model "${model || 'unknown'}", codename "${name || 'unknown'}"). `
        + `Nothing has been written. The wizard sets up only those three, because it `
        + `reuses the board's own kernel and boot image.`);
    }
    // The untested-build case stays a WARNING in both flows, deliberately, and
    // it is the one place the two agree to be lenient: emOS mounts this
    // build's /system at runtime so an untested one is genuinely unknown, but
    // refusing someone whose device works is the worse error.

    // Refuse to re-provision a device already known to the controller —
    // this flow reboots into recovery, flashes a patched boot image, and
    // is destructive to wipe through. Confirmed against em_api.py
    // _merge_device(): device_id is the only identifying field on the
    // device object, and it IS ro.serialno (set at registration time in
    // em_controller.py), not a separate serial/serial_number/id field.
    if (serial && knownDevices && knownDevices.length) {
      // A row with no firmware_ver has never registered: ensure_device_token
      // creates one when the TLS token is minted, before first contact, so a
      // run that stopped after that step left a row the device never used.
      // Refusing on it cost a delete-and-retry on every bench run 2026-09-18.
      // Re-provisioning a device the controller already knows is SAFE on the
      // server: ensure_device_token returns the existing row's token and
      // leaves approval alone, so the device keeps its id, its ESPHome port,
      // its config and its Home Assistant entities. The stop is here because
      // it is usually a mistake — and because until emOS can be updated in
      // place (#573), re-running the wizard is the only upgrade path, which
      // makes "keep the record" the option most people actually want.
      const { action, device: match } =
        duplicateVerdict(knownDevices, serial, keepRecordRef.current);
      if (action === 'keep') {
        addLog(`Re-provisioning "${match.label || match.device_id}", keeping its `
             + `controller record — its port, config and Home Assistant `
             + `entities are unchanged.`, 'ok');
      } else if (action === 'stop') {
        // Close the live ADB session before throwing — otherwise the
        // transport stays open and _lastUsbDevice keeps pointing at it.
        // On retry, requestDevice() disconnects the WebUSB interface but
        // the device-side adbd session was never told to close, so the
        // next Transport.authenticate() races a half-torn-down session
        // and hangs at "Authenticating ADB…". Mirrors the clean-exit
        // close()/setAdb(null) a few lines below.
        //
        // Closing the transport can surface as a USB disconnect, and this
        // path is about to throw a message the operator needs to read. The
        // listener must not overwrite it with "the step was abandoned".
        expectDisconnect.current = true;
        await c.close();
        setAdb(null);
        const err = new Error(
          `This Echo (serial ${serial}) is already registered with the controller ` +
          `as "${match.label || match.device_id}". Choose below: re-provision it and ` +
          `keep its record, or delete the record.`
        );
        err.matchedDeviceId = match.device_id;
        throw err;
      }
    }

    // Mode-3 FireOS Root-ADB on crumpet (SLC NAND): no TWRP exists on this
    // board, and adbd already runs as root with /data mounted RW and /proc/mtd
    // accessible. Keep this USB session and install straight onto the inactive
    // boot slot so the running Mode-3 slot stays untouched as a fallback.
    crumpetDirectRef.current = false;
    if (board === 'crumpet' && !inRecovery) {
      const m3 = await c.shell(
        'echo "UID=$(id -u 2>/dev/null)"; '
        + 'grep -q \'"boot_a"\' /proc/mtd 2>/dev/null && grep -q \'"boot_b"\' /proc/mtd 2>/dev/null '
        + '&& grep -q \'"misc"\' /proc/mtd 2>/dev/null && echo MTD=yes || echo MTD=no');
      const uid = ((m3.match(/^UID=(\S+)/m) || [])[1] || '').trim();
      const hasMtd = /^MTD=yes$/m.test(m3);
      if (uid !== '0') {
        expectDisconnect.current = true;
        try { await c.close(); } catch {}
        setAdb(null);
        throw new Error(
          `Echo Dot 3rd gen Refresh (crumpet) needs root ADB over USB (Mode-3 FireOS Root-ADB) `
          + `before running the wizard — got uid ${uid || 'unknown'}. Nothing has been written.`);
      }
      if (!hasMtd) {
        expectDisconnect.current = true;
        try { await c.close(); } catch {}
        setAdb(null);
        throw new Error(
          'Could not find boot_a, boot_b and misc in /proc/mtd on this crumpet. '
          + 'Nothing has been written.');
      }
      crumpetDirectRef.current = true;
      addLog(`Android ${effRelease || '?'} Mode-3 Root-ADB confirmed on crumpet — no TWRP reboot `
           + 'needed; keeping this USB session.', 'ok');
      return c;
    }

    // Already where the next step needs the device: say so and keep the
    // connection, rather than rebooting recovery into recovery and making the
    // operator re-pick the same device from the USB picker.
    if (inRecovery) {
      addLog('Already in TWRP — no reboot needed, and the next step reuses this '
           + 'connection.', 'ok');
      return c;
    }
    // Was hardcoded "FireOS 5 confirmed", which the emOS flow prints at a
    // FireOS 6 device it has just identified as FireOS 6 two lines above.
    addLog(`Android ${effRelease || '?'} confirmed. Rebooting to TWRP recovery…`);
    expectDisconnect.current = true;
    try { await c.shell('reboot recovery'); } catch {}
    await c.close();
    setAdb(null);
    addLog('Device is rebooting into TWRP. The Dot has no screen — wait about 15 '
         + 'seconds for it to come back as "Echo" in the USB picker, then click '
         + '"Connect to TWRP".', 'warn');
    return null;
  }

  async function runConnectTwrp() {
    // Reuse the connection rather than asking WebUSB for a second claim on an
    // interface we already hold. Step 1 now keeps its handle when it finds the
    // device already in recovery, and calling requestDevice() again against
    // that same open claim fails — the picker returns, the authenticate races
    // a session that was never torn down, and the step dies with "Step
    // cancelled" or a spurious disconnect. Measured 2026-09-06: two failed
    // attempts before a third succeeded, purely from the handle step 1 kept.
    // Same hazard reconnectAdb documents from the other direction.
    // adbRef for the same reason captureDiagnostics uses it: this decides
    // whether a handle exists, and step 1 may have set one in a callback this
    // render has not seen. Asking WebUSB for a second claim on a live
    // interface is the failure documented above, so reading stale here costs
    // the step rather than a log line.
    const held = adbRef.current;
    if (held && crumpetDirectRef.current) {
      addLog('Mode-3 Root-ADB session active on crumpet — skipping TWRP and reusing this session.', 'ok');
      return held;
    }
    if (held && _bannerMode(held.banner) === 'twrp') {
      addLog('Already connected to TWRP — reusing the existing session.', 'ok');
      return held;
    }
    const c = await _ADB.Client.requestDevice(addLog);
    c._log = msg => addLog(`  adb: ${msg}`);
    setAdb(c);
    // TWRP on this device identifies itself via the ADB banner product name
    // ("omni_biscuit"), not via ro.bootmode or /sbin/recovery.
    // The banner is already logged by requestDevice; check it directly.
    const banner = c.banner ?? '';
    if (!banner.toLowerCase().includes('omni') && !banner.toLowerCase().includes('twrp') && !banner.toLowerCase().includes('recovery')) {
      throw new Error(`Device banner is "${banner}" — expected TWRP (omni_biscuit). `
      + 'The device is not in recovery. Give it a few more seconds and click '
      + 'Retry; the Dot has no screen, so the USB picker naming it "Echo" is '
      + 'the only sign it has got there.');
    }
    addLog('TWRP confirmed.', 'ok');
    return c;
  }

  // Optional factory reset, chosen at step 0 and run at the end of Connect to
  // TWRP: after the device is in recovery, before EchoMuse and the WiFi
  // skeleton are written to /data. Later it would destroy what those steps
  // installed.
  //
  // emOS flow ONLY. On FireOS 5 a data wipe also takes f1r30s's state with
  // it, and the device then needs f1r30s installed again before it will boot
  // rooted — which this wizard does not do (#269 Part 1).
  //
  // `twrp wipe data` is TWRP's Factory_Reset(): everything in /data except
  // lost+found, misc/vold and (on data-media builds) media/. That includes
  // /data/nvram, which is safe on biscuit: it has no nvram partition, so the
  // WIFI file there is only libcustom_nvram's compiled default, and the MACs
  // and mic/ALS calibration live in idme (measured 2026-09-19). Install
  // EchoMuse rewrites the WIFI record from this device's /system
  // (ensureWifiNvram), since emOS never runs the daemon that would.
  //
  // Neither command's exit status means anything, so the result is checked
  // with _wipeVerdict.
  async function runWipeData(c) {
    if (crumpetDirectRef.current) {
      addLog('Factory reset (twrp wipe data) is skipped on Mode-3 crumpet; /data is preserved.', 'warn');
      return;
    }
    addLog('Wiping /data and /cache (TWRP factory reset)…', 'warn');
    const out = (await c.shell('twrp wipe data 2>&1; twrp wipe cache 2>&1')).trim();
    if (out) addLog(`  → ${out.replace(/\n/g, '\n  → ')}`);
    const probe = await c.shell(
      'mount /data 2>/dev/null; mount /cache 2>/dev/null; '
      + 'echo "DATA=$(grep -c \' /data \' /proc/mounts)"; '
      + 'L=; for d in system app local emos adb; do [ -e /data/$d ] && L="$L $d"; done; '
      + 'echo "LEFT=$L"; '
      + 'echo "CACHE=$(ls -A /cache 2>/dev/null | tr \'\\n\' \' \')"; '
      + 'echo _WIPECHK');
    const v = _wipeVerdict(probe);
    if (!v.ok) {
      throw new Error(`${v.why} The device is still in TWRP and nothing else `
        + 'has been written. Retry this step, or wipe from TWRP\'s Wipe menu.');
    }
    if (v.cacheLeft.length) addLog(`  /cache still holds: ${v.cacheLeft.join(', ')}`, 'warn');
    // A reformat (non-data-media builds) takes media/ with it, and the install
    // steps stage their uploads through /sdcard → /data/media/0.
    await c.shell('mkdir -p /data/media/0');
    addLog('Wiped.', 'ok');
  }

  // Where the patched kernel is allowed to land, decided from a probe of the
  // device rather than from trusting a symlink.
  //
  // This device has layers below FireOS that EchoMuse does not write: the
  // preloader, LK, and the partitions holding amonet's unlock payload. The
  // FireOS kernel and ramdisk live elsewhere, and a kernel written over the
  // payload costs the unlock and means running amonet again. So the one
  // partition write the wizard performs is checked against where it is about
  // to go rather than trusting the symlink to be pointing where it was last
  // time.
  //
  // THE BY-NAME MAP DIFFERS BETWEEN TWRP AND ANDROID, and a rule written
  // against one is wrong in the other. Measured on hardware 2026-08-08:
  //
  //            TWRP    Android
  //   boot_a          p10        p17
  //   boot_a_x        p10        p10
  //   boot_a_amonet   p17          -
  //
  // TWRP remaps the bare names onto the kernel partitions and exposes the
  // payload explicitly as *_amonet, which is the remapping R0rt1z2's thread
  // describes TWRP as doing for you. So under TWRP `boot_a` is SAFE and under
  // Android it is the payload. Match on the suffix, never on the bare name
  // alone, and read every alias of the target rather than one: p10 answers to
  // both boot_a and boot_a_x, so keeping a single name per partition makes the
  // verdict depend on glob order.
  //
  // An unresolvable target is refused rather than warned about: dd to a name
  // that is not a block device creates an ordinary file in TWRP's tmpfs, so
  // nothing reaches flash and the failure surfaces later as a confusing
  // magiskboot error on a zero-byte image.
  //
  // A target with no names at all is allowed through with a warning. Not being
  // able to read by-name is not evidence of danger, and refusing on it would
  // block any device whose TWRP lays that directory out differently — the same
  // reading the OTA free-space check applies to an unreadable df.
  // Android boot image v0-v2 stores a 512-byte, NUL-terminated cmdline at
  // bytes 64..575. The wizard only owns the SELinux argument: replace an
  // existing enforce token in place, or append permissive if absent, keeping
  // every other argument and all bytes outside the field untouched.
  function patchBootCmdline(bootImg) {
    // Keep the field bounds and terminator rules aligned with em_emos_build.pack
    // and emos/mkboot.py (whose byte-for-byte parity is tested by test_agrees_with_mkboot).
    // This wizard additionally replaces enforce: the first occurrence wins.
    const fieldStart = 64;
    const fieldEnd = 576;
    if (!bootImg || bootImg.length < fieldEnd) {
      throw new Error(
        `Boot image is too short for its cmdline field (${bootImg?.length || 0} bytes).`);
    }

    const field = bootImg.slice(fieldStart, fieldEnd);
    const used = field.indexOf(0);
    if (used < 0) throw new Error('Boot cmdline has no NUL terminator in its field.');
    // Map each byte to one character so unrelated, even non-UTF-8, bytes are
    // copied exactly rather than replaced by the text decoder.
    const existing = String.fromCharCode(...field.slice(0, used));
    const argument = 'androidboot.selinux=permissive';
    let found = false;
    let cmdline = existing.replace(/(^|[ \t\r\n\v\f])androidboot\.selinux=([^ \t\r\n\v\f]*)/g,
      (token, space, value) => {
        if (value !== 'enforce' && value !== 'permissive') {
          throw new Error('Boot cmdline already specifies a conflicting androidboot.selinux value.');
        }
        found = true;
        return space + argument;
      });
    if (!found) {
      const needsSpace = used > 0 && !/[ \t\r\n\v\f]/.test(existing.at(-1));
      cmdline += `${needsSpace ? ' ' : ''}${argument}`;
    }
    // Keep one byte for the terminator; never truncate a FireOS argument.
    if (cmdline.length >= field.length) {
      throw new Error(
        `Boot cmdline is too long to set ${argument} without truncating FireOS arguments.`);
    }

    const patched = new Uint8Array(bootImg);
    patched.set(Uint8Array.from(cmdline, char => char.charCodeAt(0)), fieldStart);
    patched[fieldStart + cmdline.length] = 0;
    return patched;
  }

  // Two unlock generations put the boot partition in two different places.
  //
  // amonet v1 INVERTS the by-name map under TWRP: the bare boot_a points at
  // the unlock payload and TWRP publishes /dev/block/other-boot for the real
  // kernel. Everything below the `v1` comment is that layout, unchanged.
  //
  // amonet v2 does not invert anything. It protects itself by pointing lk,
  // preloader and tee at /tmp/ota-decoy/ instead, so an OTA writing a
  // bootloader writes to tmpfs — which is why boot_a/boot_b are left pointing
  // at real flash and there is no other-boot, no _x alias and no _amonet
  // alias anywhere (v2 keeps its payload in expdb). Measured on a v2 device,
  // TWRP 3.7.0_9-0, 2026-09-13.
  //
  // The consequence that matters: v1 got the ACTIVE slot for free, because
  // other-boot named it. v2 flips the active slot on every install, so the
  // slot has to be read at the moment the wizard runs — `ro.boot.slot_suffix`,
  // which the bootloader sets on the kernel cmdline and TWRP itself uses.
  // Never default to boot_a: escrowing the wrong slot backs up the other
  // image while calling it a backup, and flashing it leaves the device
  // booting what it booted before, which reads as the flash doing nothing.
  // ── Which slot holds stock, and which one emOS goes in ───────────────────
  //
  // An emOS install is a PAIR: the stock boot image we built from, and the
  // FireOS userspace it was read beside. Which slot emOS occupies is NOT a
  // free choice on amonet v2: its bootloader only ever starts boot_a (#544,
  // see chooseBootSlots).
  //
  // So the stock boot image is never overwritten. It is the build reference,
  // it is the only way back to FireOS, and it is the only way to rebuild an
  // emOS image later — the packer needs a stock kernel and DTBs, and we ship
  // neither. Writing the slot the device happens to have BOOTED, which is what
  // this used to do, destroys it on every provision: a stock device boots the
  // slot its stock image is in.
  //
  // Note /system is never written by any of this. Both system partitions hold
  // Amazon's userspace on every device, untouched, which is why a device with
  // emOS in both boot slots still runs.
  //
  // Three states per slot, off one 512-byte header read:
  //   absent  no such partition
  //   empty   no ANDROID! magic — nothing bootable there
  //   ours    magic, and our own emos.system= on the cmdline
  //   stock   magic, no stamp — somebody else's, i.e. Amazon's
  // Whether a boot image is OURS, judged from its cmdline.
  //
  // The same two markers the emOS flow's slot probe uses, and they must stay
  // in step: `emos.system=` is stamped by the packer but only since 2026-09-14,
  // so every emOS image built before that carries no stamp at all;
  // `ramoops.mem_address=0x44400000` has been appended to every image the
  // packer has ever built. The full ADDRESS rather than the bare key, because
  // it names the region the vendor device tree reserves for us.
  //
  // Here the two ways of being wrong are not equal in the other direction from
  // the escrow: reading OURS as stock patches an emOS image with Magisk and
  // bootloops the device, and reading stock as ours only refuses a provision
  // somebody can retry.
  function isOurBootImage(cmdline) {
    const c = cmdline || '';
    return c.includes('emos.system=')
        || c.includes('ramoops.mem_address=0x44400000');
  }

  // What step 0 should do about a serial the controller may already know.
  //
  // 'proceed' — nobody has this serial, or the row has never registered
  //   (`firmware_ver` NULL). ensure_device_token creates a row when the TLS
  //   token is minted, before first contact, so a run that stopped after that
  //   step leaves one the device never used; refusing on it cost a
  //   delete-and-retry on every bench run 2026-09-18.
  // 'keep' — the operator asked to re-provision this exact device without
  //   deleting it. Safe on the server: ensure_device_token returns the stored
  //   token and leaves approval alone, so the device keeps its id, its
  //   ESPHome port, its config and its Home Assistant entities.
  // 'stop' — a live device, and the operator has not said which they meant.
  //
  // Matched on the SERIAL being contained in the device_id, as the registry
  // does, so a device_id carrying a prefix still resolves.
  function duplicateVerdict(knownDevices, serial, keepRecordFor) {
    const device = (knownDevices || []).find(
      d => d && d.device_id && d.device_id.includes(serial) && d.firmware_ver);
    if (!device) return { action: 'proceed', device: null };
    // Compared against the matched device, never against the typed serial: a
    // stale flag from an earlier device in the same wizard session must not
    // wave through a different one.
    if (keepRecordFor && keepRecordFor === device.device_id) {
      return { action: 'keep', device };
    }
    return { action: 'stop', device };
  }

  function classifyBootSlots(probe) {
    const out = { a: { state: 'absent', dev: '' }, b: { state: 'absent', dev: '' },
                  sys: { a: '', b: '' } };
    for (const m of probe.matchAll(/^SLOT ([ab]) (\S+) ?(\S*)$/gm)) {
      out[m[1]] = { state: m[2], dev: m[3] || '' };
    }
    for (const m of probe.matchAll(/^SYS ([ab]) (\S+)$/gm)) out.sys[m[1]] = m[2];
    return out;
  }

  // The decision, pure so it can be tested without a device.
  //
  // **amonet v2's bootloader on biscuit starts boot_a whatever the BCB says**
  // (#544). The BCB only changes androidboot.slot_suffix: measured on the
  // spare 2026-09-17, BCB B-active booted the emOS image in boot_a with
  // `slot_suffix=_b`, and the reporter's B-active boot ran the stock image in
  // boot_a while a marker stamped into boot_b never appeared. So emOS always
  // goes in slot A, and the stock image is KEPT in slot B — copied there from
  // A first when A holds the only one.
  //
  // `suffix` (ro.boot.slot_suffix) is therefore no guide to what is running,
  // and is not used to choose anything.
  function chooseBootSlots(slots, suffix) {
    const st = (s) => slots[s].state;
    if (st('a') !== 'stock' && st('b') !== 'stock') {
      const both = st('a') === 'ours' && st('b') === 'ours';
      return { ok: false, reason: both
        ? 'Both boot slots already hold emOS, so there is no stock FireOS boot '
          + 'image on this device to build from or fall back to. Restore your '
          + 'escrowed boot image into one slot first, then run this again.'
        : 'Neither boot slot holds a stock FireOS boot image, so there is '
          + 'nothing to build an emOS image from. Nothing has been read or '
          + 'written.' };
    }
    if (!slots.a.dev) {
      return { ok: false, reason:
        'Slot A is where emOS has to go — it is the only slot this bootloader '
        + 'starts — but /dev/block/by-name/boot_a did not resolve to a block '
        + 'device. Nothing has been read or written.' };
    }

    // Stock in A: build from it, and make sure B keeps a copy before A is
    // overwritten. Stock only in B: build from B, which stays as it is.
    const donor = st('a') === 'stock' ? 'a' : 'b';
    const preserve = donor === 'a' && st('b') !== 'stock';
    if (preserve && !slots.b.dev) {
      return { ok: false, reason:
        'Slot A holds the only stock FireOS boot image and emOS has to replace '
        + 'it, but there is no slot B to keep a copy in '
        + '(/dev/block/by-name/boot_b did not resolve). Nothing has been read '
        + 'or written.' };
    }

    // The system partition PAIRED with the donor — stamped into the image so
    // emOS mounts the userspace it was built beside rather than assuming.
    const sysDev = slots.sys[donor] || '';
    const sysPart = (sysDev.match(/mmcblk0p(\d+)$/) || [])[1];
    if (!sysPart) {
      return { ok: false, reason:
        `Could not resolve system_${donor} to a partition `
        + `(/dev/block/by-name/system_${donor} reads "${sysDev || 'nothing'}"). `
        + 'emOS needs Amazon\'s userspace from that slot to run, so the image '
        + 'cannot be built without knowing which one it is.' };
    }

    const kept = preserve
      ? `stock FireOS is copied to slot B and kept there (slot B holds ${st('b')} today)`
      : donor === 'a'
        ? 'slot B already holds a stock FireOS image and keeps it'
        : 'stock FireOS stays in slot B';
    return { ok: true, donor, target: 'a',
             donorDev: slots[donor].dev, targetDev: slots.a.dev,
             preserveDev: preserve ? slots.b.dev : '',
             systemPart: Number(sysPart),
             reason: `emOS goes in slot A, the slot this bootloader starts; ${kept}; `
                   + `built from slot ${donor.toUpperCase()} against system_${donor} `
                   + `(p${sysPart})` };
  }

  // Slot choice for SLC NAND A/B boards (crumpet) installed directly from
  // Mode-3 FireOS Root-ADB. Unlike amonet v2 on biscuit, crumpet's LK obeys
  // the Amazon rolling BCB in misc, so emOS ALWAYS goes into the INACTIVE
  // slot — leaving the running Mode-3 Root-ADB slot untouched as a fallback.
  // The build reference prefers a stock image in the inactive slot, falling
  // back to the running Mode-3 slot on re-provision (both carry the stock
  // FireOS 6 32-bit ARM kernel + DTBs).
  function chooseCrumpetBootSlots(slots, suffix, sizes) {
    const sz = sizes || {};
    if (!/^_[ab]$/.test((suffix || '').trim())) {
      return { ok: false, reason:
        `Could not read which slot crumpet booted (ro.boot.slot_suffix is `
        + `${suffix ? `"${suffix}"` : 'empty'}). Refusing to guess which boot slot is inactive.` };
    }
    const booted = suffix.trim() === '_b' ? 'b' : 'a';
    const target = booted === 'a' ? 'b' : 'a';
    if (!slots[booted] || slots[booted].state !== 'stock' || !slots[booted].dev) {
      return { ok: false, reason:
        `Running Mode-3 fallback slot boot_${booted} is not a readable FireOS boot image `
        + `(${slots[booted]?.state || 'absent'}). Refusing to erase the other slot without a usable fallback.` };
    }
    if (!slots[target] || !slots[target].dev) {
      return { ok: false, reason:
        `Inactive boot slot boot_${target} did not resolve to an MTD device. `
        + 'Nothing has been read or written.' };
    }
    if (slots[target].state === 'unreadable') {
      return { ok: false, reason:
        `Inactive boot slot boot_${target} (${slots[target].dev}) could not be read `
        + '(I/O or ECC error). Refusing to overwrite an unreadable slot.' };
    }
    let donor = '';
    if (slots[target].state === 'stock') donor = target;
    else if (slots[booted] && slots[booted].state === 'stock' && slots[booted].dev) donor = booted;
    if (!donor) {
      return { ok: false, reason:
        'Neither boot slot holds a FireOS boot image to build emOS from. '
        + 'Nothing has been read or written.' };
    }
    return {
      ok: true,
      mtd: true,
      booted,
      donor,
      target,
      donorPart: `boot_${donor}`,
      targetPart: `boot_${target}`,
      donorDev: slots[donor].dev,
      targetDev: slots[target].dev,
      targetSize: Number(sz[target] || 0),
      preserveDev: '',
      systemPart: null,
      reason: `emOS goes in inactive slot ${target.toUpperCase()} (boot_${target}), keeping `
            + `Mode-3 FireOS in slot ${booted.toUpperCase()} untouched; built from slot `
            + `${donor.toUpperCase()} (boot_${donor})`,
    };
  }

  // ── Is this Echo in a state emOS can be built from? (#619) ────────────────
  //
  // The unlock, the recovery, both system partitions and every stock kernel
  // must agree on ONE FireOS generation, and each fact must be READ, not
  // inferred. #619 was amonet 2 with a FireOS 6 flash that never finished:
  // expdb and TWRP said amonet 2, boot_b and system_b still held FireOS 5, and
  // the wizard built a consistent FireOS 5 image that amonet 2's bootloader
  // cannot boot. Every check it had passed, because each looked at one thing.
  //
  // Stricter than _unlockVerdict on purpose. That decides which FLOW a device
  // takes at step 0, where "no evidence" must not refuse a working device.
  // This runs before the first read that feeds a write, and here a fact that
  // cannot be read is a refusal: the cost is a retry, and the alternative is
  // a boot loop that needs recovery over USB.

  // What emOS runs from Amazon's userspace, relative to the tree root (the
  // partition root on FireOS 5, <partition>/system on FireOS 6). Taken from
  // emos/init/init.c and checked against 15LE (FireOS 6.5.7.4) and C95
  // (FireOS 5.5.5.4), 2026-09-25. e2fsck checks /data on every boot. FireOS 6
  // runs emOS's own supplicant and udhcpc, so Amazon's are only needed on 5;
  // busybox and wpa_cli are fallbacks behind emOS's own in /sbin, so they are
  // not required. wmt_launcher and 6620_launcher are how init tells the two
  // layouts apart. donor_gate.test.mjs pins every binary here against init.c.
  function _emosSystemFiles() {
    return {
      5: ['bin/sh', 'bin/linker', 'bin/e2fsck', 'bin/wmt_loader', 'bin/6620_launcher',
          'bin/wpa_supplicant', 'bin/dhcpcd',
          'etc/firmware/WIFI_RAM_CODE_8163', 'etc/firmware/WMT_SOC.cfg'],
      6: ['bin/sh', 'bin/linker', 'bin/e2fsck', 'vendor/bin/wmt_loader', 'vendor/bin/wmt_launcher',
          'vendor/firmware/WIFI_RAM_CODE_8163', 'vendor/firmware/WMT_SOC.cfg'],
      // The Dot 3's WiFi is an MT7668 on SDIO, which init brings up from these
      // two modules (sdio_wifi_bringup) rather than biscuit's MT6620 tools. Its
      // firmware is loaded by the kernel from /system/vendor/firmware, by name
      // the driver chooses, so it is not listed. Bluetooth's btmtksdio.ko is
      // not required: emOS without it still serves voice. No e2fsck: the
      // donut's FireOS 6 has none (only vendor/bin/fsck_msdos_mtk, 41C8
      // 2026-11-15), so emOS carries its own and the controller refuses a
      // donut payload without it (em_emos_ota.NEEDS_OWN_E2FSCK, #1182).
      donut: ['bin/sh', 'bin/linker',
              'lib/modules/wlan_mt76x8_sdio_prealloc.ko', 'lib/modules/wlan_mt76x8_sdio.ko'],
      crumpet: ['bin/sh', 'bin/linker',
                'lib/modules/wlan_mt76x8_sdio_prealloc.ko', 'lib/modules/wlan_mt76x8_sdio.ko'],
    };
  }

  // One read-only pass: where lk_a is (its bytes are pulled and read in the
  // browser, never through `od`), the TWRP version, then BOTH system
  // partitions, each mounted privately read-only as _sysreadScript does and for
  // its reasons. Every required file is checked for both generations; the
  // verdict decides which list applies. `-s`: an empty file is as useless as a
  // missing one.
  //
  // Partitions are found by the kernel's own GPT name (PARTNAME in sysfs)
  // first, and TWRP's by-name map only as a fallback. amonet 1's TWRP 3.2.3
  // read expdb as unreadable through the by-name + `od` path on C95
  // (2026-09-25), and the kernel publishes the GPT names whatever a recovery
  // does with its links.
  function _donorProbeScript(files) {
    const all = [...new Set(Object.values(files).flat())].join(' ');
    return (
      'part() { for u in /sys/block/mmcblk0/mmcblk0p*/uevent; do '
      + 'if grep -qx "PARTNAME=$1" "$u" 2>/dev/null; then d=${u%/uevent}; echo "/dev/block/${d##*/}"; return; fi; done; '
      + 'for d in /dev/block/platform/*/by-name /dev/block/by-name; do '
      + 'if [ -e "$d/$1" ]; then readlink -f "$d/$1"; return; fi; done; }; '
      + 'echo "LKDEV=$(part lk_a)"; '
      + 'T=$(getprop ro.twrp.version); '
      + '[ -z "$T" ] && T=$(grep -m1 -o \'Starting TWRP [0-9][^ ]*\' /tmp/recovery.log 2>/dev/null | sed \'s/^Starting TWRP //\'); '
      + 'echo "TWRP=$T"; '
      + 'for x in a b; do S=$(part system_$x); '
      + 'echo "SYS_${x}_node=$S"; [ -b "$S" ] || continue; '
      + 'M=$(mount | sed -n "s|^$S on \\([^ ]*\\) .*|\\1|p" | sed -n 1p); OWN=""; '
      + 'if [ -z "$M" ]; then M=/tmp/em_donor_$x; mkdir -p "$M"; OWN=1; '
      + 'if ! mount -o ro "$S" "$M" 2>/dev/null; then echo "SYS_${x}_mount=fail"; rmdir "$M" 2>/dev/null; continue; fi; fi; '
      + 'echo "SYS_${x}_mount=ok"; '
      + 'if [ -f "$M/system/build.prop" ]; then L=nested; R="$M/system"; '
      + 'elif [ -f "$M/build.prop" ]; then L=root; R="$M"; else L=none; R="$M"; fi; '
      + 'echo "SYS_${x}_layout=$L"; '
      + 'for k in release name incremental; do '
      + 'echo "SYS_${x}_$k=$(grep -m1 "^ro.build.version.$k=" "$R/build.prop" 2>/dev/null | cut -d= -f2-)"; done; '
      + `for f in ${all}; do if [ -s "$R/$f" ]; then echo "FILE_$x $f yes"; else echo "FILE_$x $f no"; fi; done; `
      + '[ -n "$OWN" ] && { umount "$M" 2>/dev/null; rmdir "$M" 2>/dev/null; }; '
      + 'done; echo _DONORPROBE_OK');
  }

  function parseDonorProbe(out) {
    const text = out || '';
    const pick = k => ((text.match(new RegExp('^' + k + '=(.*)$', 'm')) || [])[1] || '').trim();
    const sys = {};
    for (const x of ['a', 'b']) {
      const files = {};
      for (const m of text.matchAll(new RegExp(`^FILE_${x} (\\S+) (yes|no)$`, 'gm'))) files[m[1]] = m[2];
      sys[x] = { node: pick(`SYS_${x}_node`), mount: pick(`SYS_${x}_mount`),
                 layout: pick(`SYS_${x}_layout`), release: pick(`SYS_${x}_release`),
                 name: pick(`SYS_${x}_name`), build: pick(`SYS_${x}_incremental`), files };
    }
    // `lk` is filled in by the caller from bytes it pulls off lkDev.
    return { complete: text.includes('_DONORPROBE_OK'), lkDev: pick('LKDEV'),
             lk: pick('LK').toLowerCase(), twrp: pick('TWRP'),
             activeSlot: pick('ACTIVE_SLOT'), targetSlot: pick('TARGET_SLOT'), sys };
  }

  // The kernel's architecture from the head of a boot image — the builder's
  // own rule (em_emos_build.reference_kernel_arch), so the gate and the build
  // cannot disagree: an ARM zImage carries 0x016f2818 at 0x24; an AArch64
  // kernel is gzip whose Image carries "ARM\x64" at 0x38. '' when neither can
  // be shown, which the verdict refuses.
  async function _kernelArchOf(bytes) {
    if (!bytes || bytes.length < 64) return '';
    if (new TextDecoder().decode(bytes.subarray(0, 8)) !== 'ANDROID!') return '';
    const dv = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    const page = dv.getUint32(36, true);
    const k = page + 0x200;
    if (!page || k + 0x40 > bytes.length) return '';
    if (dv.getUint32(page, true) !== 0x58881688) return '';
    if (dv.getUint32(k + 0x24, true) === 0x016f2818) return 'arm';
    if (bytes[k] !== 0x1f || bytes[k + 1] !== 0x8b) return '';
    // Only the first 0x40 bytes of the Image are needed, from a stream that is
    // cut off: read until there are enough, then drop the rest.
    let head = new Uint8Array(0);
    try {
      const ds = new DecompressionStream('gzip');
      const w = ds.writable.getWriter();
      w.write(bytes.subarray(k)).catch(() => {});
      w.close().catch(() => {});
      const r = ds.readable.getReader();
      while (head.length < 0x40) {
        const { value, done } = await r.read();
        if (done) break;
        const t = new Uint8Array(head.length + value.length);
        t.set(head); t.set(value, head.length); head = t;
      }
      r.cancel().catch(() => {});
    } catch { /* a truncated stream that yielded nothing proves nothing */ }
    return head.length >= 0x3c && head[0x38] === 0x41 && head[0x39] === 0x52
        && head[0x3a] === 0x4d && head[0x3b] === 0x64 ? 'arm64' : '';
  }

  // The decision. `layout` is classifyBootTarget's ('v1'|'v2'); `heads` is
  // every STOCK boot image the plan reads or keeps, as {name, arch}.
  //
  // Which system partitions must pass is decided by one question, asked the
  // same way on every device: which ones does the image, or its way back,
  // actually depend on? Those refuse; any other is reported as a warning and
  // cannot block, so a device's outcome never depends on a slot it does not
  // use.
  //   amonet 2: BOTH. The slot plan may build from either, and the stock
  //     image kept in B boots against system_b (#619).
  //   amonet 1: system_a, which must be mmcblk0p13 — an amonet 1 image
  //     carries no emos.system= stamp, so emOS mounts SYSTEM_PART_DEFAULT
  //     (emos/init/init.c). C95 on 2026-09-25 had FireOS 6 in system_b beside
  //     a working FireOS 5 system_a; that is a warning, not a refusal.
  // Radar (board 'radar') has one unlock, amonet-radar, and only ever FireOS 6,
  // so lk_a's head tells nothing there and is not asked for; everything after
  // the unlock is the amonet 2 check unchanged.
  function donorVerdict({ probe, layout, heads, files, board = 'biscuit' }) {
    const why = [], seen = [], notes = [];
    if (!probe || !probe.complete) {
      return { ok: false, gen: 0, confirmed: seen, notes, reason:
        'The check of this Echo\'s partitions did not finish, so nothing about it can be '
        + 'trusted yet. Nothing has been written. Check the cable and try this step again.' };
    }
    // Radar, donut and crumpet each have their own unlock, none of which leaves
    // amonet-biscuit's LK. On crumpet (Mode-3 Root-ADB, SLC NAND MTD), there is
    // no TWRP either — the active root ADB session over /proc/mtd is the unlock.
    const radar = board === 'radar', donut = board === 'donut', crumpet = board === 'crumpet';
    const own = radar || donut || crumpet;
    const ownName = radar ? 'Echo 2nd gen (radar)'
                  : donut ? 'Echo Dot 3rd gen (donut)'
                          : 'Echo Dot 3rd gen Refresh (crumpet)';
    const amonet = _amonetLk(probe.lk);
    const lkSays = amonet ? `lk_a holds amonet ${amonet}'s LK` : 'lk_a holds neither amonet\'s LK';
    const tw = probe.twrp;
    let gen = 0, unreadable = false;
    if (crumpet) {
      if (layout === 'mtd') gen = 6;
      else why.push(`expected SLC NAND MTD layout on ${ownName}, got "${layout || 'unknown'}"`);
    } else if (!own && !probe.lk) {
      unreadable = true;
      why.push('the wizard could not read the lk_a partition, so it cannot tell amonet 1 from amonet 2');
    } else if (!tw) {
      unreadable = true;
      why.push('the wizard could not read the TWRP version');
    } else if (own) {
      if (layout === 'v2') gen = 6;
      else why.push('the boot partitions carry amonet-biscuit\'s renamed (_x) entries, '
        + `which an ${ownName} should never have`);
    } else if (amonet === 2 && /^3\.7\.0(?![0-9])(?!_9-bboe)/.test(tw) && layout === 'v2') {
      gen = 6;
    } else if (amonet === 1 && /^3\.2\.3(?![0-9])|^3\.7\.0_9-bboe\d+$/.test(tw) && layout === 'v1') {
      gen = 5;
    } else {
      why.push(`the unlock does not add up: ${lkSays}, TWRP is ${tw}, and the boot partitions are laid out `
        + `for amonet ${layout === 'v2' ? 2 : 1} (amonet 1 means TWRP 3.2.3 or 3.7.0_9-bboe and FireOS 5; `
        + 'amonet 2 means TWRP 3.7.0 and FireOS 6)');
    }
    if (gen) {
      seen.push(crumpet ? `${ownName} Mode-3 Root-ADB, SLC NAND MTD`
              : own ? `${ownName} unlock, TWRP ${tw}`
                    : `amonet ${gen === 6 ? 2 : 1}: ${lkSays}, TWRP ${tw}`);
      // The donut runs its 32-bit FireOS 6 on a 64-bit kernel
      // (em_emos_build.FIREOS6_BOARDS), so its kernel says nothing about the
      // generation; on biscuit, radar and crumpet it decides it.
      const want = gen === 6
        ? { layout: 'nested', release: '7.', arch: donut ? 'arm64' : 'arm', label: 'FireOS 6' }
        : { layout: 'root', release: '5.', arch: 'arm64', label: 'FireOS 5' };
      const need = files[crumpet ? 'crumpet' : donut ? 'donut' : gen];
      const other = gen === 6 ? 'FireOS 5' : 'FireOS 6';
      const needed = crumpet
        ? [probe.targetSlot || (probe.activeSlot === 'b' ? 'b' : 'a')]
        : (gen === 6 ? ['a', 'b'] : ['a']);
      for (const x of ['a', 'b']) {
        const s = probe.sys[x];
        const what = s.name || (s.release ? `Android ${s.release}` : 'an unreadable build');
        let problem = '';
        if (!s.node) problem = `system_${x} does not exist`;
        else if (s.mount !== 'ok') problem = `system_${x} would not mount read-only`;
        else if (s.layout === 'none' || !s.release) problem = `system_${x} has no readable build.prop`;
        else if (s.layout !== want.layout || !s.release.startsWith(want.release)) {
          problem = `system_${x} holds ${what}, which is ${other}, not ${want.label}`;
        } else {
          const missing = need.filter(f => s.files[f] !== 'yes');
          if (missing.length) problem = `system_${x} (${what}) is missing ${missing.join(', ')}`;
        }
        if (!problem && gen === 5 && x === 'a' && s.node !== '/dev/block/mmcblk0p13') {
          problem = `system_a is ${s.node}, but an amonet 1 image mounts /dev/block/mmcblk0p13`;
        }
        if (!needed.includes(x)) {
          notes.push(problem
            ? `${problem} — this image does not use system_${x}, so it is not a reason to stop`
            : `system_${x}: ${what}, not used by this image`);
        } else if (problem) {
          why.push(problem);
        } else {
          seen.push(`system_${x}: ${what}${s.build ? ` (${s.build})` : ''}, `
                  + `all ${need.length} files emOS uses present`);
        }
      }
      if (!heads || !heads.length) why.push('there is no stock boot image to build from');
      for (const h of heads || []) {
        if (!h.arch) why.push(`the kernel in ${h.name} could not be identified as 32- or 64-bit`);
        else if (h.arch !== want.arch) {
          why.push(donut ? `${h.name} holds a 32-bit kernel, not the 64-bit kernel an ${ownName} runs`
                         : `${h.name} holds a ${h.arch === 'arm' ? '32-bit (FireOS 6)' : '64-bit (FireOS 5)'} `
                 + `kernel, not ${want.label}'s`);
        } else seen.push(`${h.name}: ${want.label} kernel (${h.arch === 'arm' ? '32' : '64'}-bit)`);
      }
    }
    if (!why.length) return { ok: true, gen, confirmed: seen, notes };
    const fix = crumpet && gen === 6
      ? ` An ${ownName} needs a valid FireOS 6 /system in the target slot `
        + `(system_${probe.targetSlot || 'b'}) and a 32-bit ARM kernel to build from.`
      : gen === 6
      ? ` ${own ? `An ${ownName}` : 'amonet 2'} needs FireOS 6 in BOTH slots. If the FireOS 6 flash from the unlock `
        + 'instructions did not complete for both, finish it, then run this step again.'
      : gen === 5
        ? ' amonet 1 needs FireOS 5 in system_a (mmcblk0p13) and a FireOS 5 kernel to build from.'
        : unreadable
          ? ' The Echo is unlocked, since it is in TWRP; this is the wizard failing to read it. '
            + 'Try this step again, and if it repeats, use Download diagnostics and attach the '
            + 'file to an issue.'
          : ' EchoMuse only builds for amonet 1 with TWRP 3.2.3 and FireOS 5, or amonet 2 with '
            + 'TWRP 3.7.0 and FireOS 6. A TWRP or amonet updated by hand would explain this; '
            + 'please open an issue with Download diagnostics attached.';
    return { ok: false, gen, confirmed: seen, notes, reason:
      `This Echo is not in a state emOS can be built from: ${why.join('; ')}. `
      + `Nothing has been written.${fix}` };
  }

  function classifyBootTarget(probe) {
    const target = (probe.match(/TARGET=(\S*)/) || [])[1] || '';
    const isBlock = /ISBLK=yes/.test(probe);
    const entries = [...probe.matchAll(/^NAME (\S+) (\S+)$/gm)];
    const namesFor = (dev) => {
      const out = [];
      for (const m of entries) if (m[2] === dev && !out.includes(m[1])) out.push(m[1]);
      out.sort();
      return out;
    };
    const names = namesFor(target);
    const label = names.length ? `${names.join(', ')} (${target})` : target;

    if (!target) {
      return { ok: false, target, names, reason:
        '/dev/block/other-boot did not resolve to anything. TWRP normally creates it; '
        + 'without it there is nothing safe to write to.' };
    }

    // `readlink -f` echoes its argument back when the path does not exist, so
    // target still reading other-boot means the alias is ABSENT rather than
    // pointing somewhere bad. Those are different states: absent is v2 and is
    // normal, whereas resolving to a non-block path is the tmpfs case below
    // and is never safe.
    if (target === '/dev/block/other-boot') {
      const suffix = ((probe.match(/SUFFIX=(\S*)/) || [])[1] || '').trim();
      const slotDev = ((probe.match(/SLOTDEV=(\S*)/) || [])[1] || '').trim();
      const slotBlock = /SLOTBLK=yes/.test(probe);

      // A v1-shaped map with no other-boot is a combination nothing has seen.
      // Refusing costs a bug report; guessing costs the unlock.
      //
      // The message carries what each alias RESOLVES TO, deduplicated. It used
      // to print bare names, and the by-name glob matches one directory per
      // platform node — so a real report read "boot_a_x, boot_a_x, boot_a_x,
      // boot_b_x, boot_b_x, boot_b_x" (#598), which looks like six partitions
      // and is two seen three times. Worse, the names alone cannot settle the
      // question they are reported for: what decides whether the bare name is
      // the kernel or amonet's payload is whether boot_a and boot_a_x point at
      // the SAME partition. Asking someone to report a line that cannot answer
      // it costs a round trip per device.
      const aliasDevs = new Map();
      for (const m of entries) {
        if (/_(amonet|x)$/.test(m[1]) && !aliasDevs.has(m[1])) aliasDevs.set(m[1], m[2]);
      }
      if (aliasDevs.size) {
        const bare = new Map();
        for (const m of entries) {
          if (/^boot_[ab]$/.test(m[1]) && !bare.has(m[1])) bare.set(m[1], m[2]);
        }
        const show = ms => [...ms].sort()
          .map(([n, d]) => `${n} → ${d}`).join(', ');
        // _x on the kernel and the bare name on a different partition, with no
        // _amonet, is amonet v1's table under a v2 unlock whose restore never
        // ran (#712, #1056). Still refused, but it is a known state with a
        // known way out, so say so rather than ask for a report. Any other
        // shape (#598's bare and _x on one partition) keeps asking.
        const keys = [...aliasDevs.keys()];
        const mixed = keys.every(n => n.endsWith('_x')
          && bare.has(n.slice(0, -2)) && bare.get(n.slice(0, -2)) !== aliasDevs.get(n));
        if (mixed) {
          return { ok: false, target, names, reason:
            `The by-name map carries ${show(aliasDevs)}`
            + (bare.size ? ` and ${show(bare)}` : '')
            + ', which is amonet v1\'s partition table under a v2 unlock. Installing v2 '
            + 'should have restored the original table, and on this Echo it has not. '
            + 'Nothing has been read or written. Reflashing FireOS will not change it. '
            + 'See the FAQ: https://github.com/wilbowes/EchoMuse/blob/main/docs/faq.md'
            + '#the-wizard-stops-at-escrow-boot-image-and-mentions-boot_a_x' };
        }
        return { ok: false, target, names, reason:
          `/dev/block/other-boot does not exist, but the by-name map carries `
          + `${show(aliasDevs)} — which belongs to the older amonet layout, `
          + 'where the bare names are not the kernel. That combination is not a state '
          + 'the wizard has seen, so nothing has been read or written.'
          + (bare.size ? ` The bare names resolve to ${show(bare)}.` : '')
          + ' Please report this with the whole line above.' };
      }
      if (!/^_[ab]$/.test(suffix)) {
        return { ok: false, target, names, reason:
          `Could not read which slot this device booted (ro.boot.slot_suffix is `
          + `${suffix ? `"${suffix}"` : 'empty'}). This device has boot_a and boot_b and `
          + 'switches between them, so there is no safe default — writing to the wrong '
          + 'one leaves the device booting the image it booted before. Nothing has been '
          + 'read or written.' };
      }
      const wanted = `boot${suffix}`;
      if (!slotDev || slotDev === `/dev/block/by-name/${wanted}`) {
        return { ok: false, target, names, reason:
          `This device booted slot ${suffix.slice(1).toUpperCase()}, but `
          + `/dev/block/by-name/${wanted} did not resolve to anything.` };
      }
      if (!slotBlock) {
        return { ok: false, target, names, reason:
          `/dev/block/by-name/${wanted} resolves to "${slotDev}", which is not a block `
          + 'device. Writing there would land in TWRP\'s tmpfs and never reach flash.' };
      }
      const slotNames = namesFor(slotDev);
      return { ok: true, layout: 'v2', slot: suffix, target: slotDev, names: slotNames,
        reason: `${slotNames.length ? `${slotNames.join(', ')} ` : ''}(${slotDev}), `
              + `the active slot ${suffix.slice(1).toUpperCase()}` };
    }

    // ── v1: other-boot exists and names the real kernel ──────────────────
    if (!isBlock) {
      return { ok: false, target, names, reason:
        `/dev/block/other-boot resolves to "${target}", which is not a block device. `
        + 'Writing there would land in TWRP\'s tmpfs and never reach flash.' };
    }
    // The payload, named explicitly. Checked before the kernel test because a
    // partition carrying both names is not one we are willing to guess about.
    if (names.some(n => n.endsWith('_amonet'))) {
      return { ok: false, target, names, reason:
        `/dev/block/other-boot resolves to ${label}, which holds amonet's unlock payload, `
        + 'not the FireOS kernel. Writing there would cost you the unlock and mean running '
        + 'amonet again, so nothing has been written. The device is still in TWRP. Please '
        + 'report this with the line above: it is not a state the wizard has seen.' };
    }
    if (names.some(n => n.endsWith('_x'))) {
      return { ok: true, layout: 'v1', target, names, reason: label };
    }
    // No _x alias and no _amonet alias, but named boot_a/boot_b: this is the
    // Android-style map, where the bare name IS the payload. The wizard should
    // never see it, since it runs in TWRP, but being wrong here is expensive
    // and being cautious costs a re-run.
    if (names.some(n => n === 'boot_a' || n === 'boot_b')) {
      return { ok: false, target, names, reason:
        `/dev/block/other-boot resolves to ${label}, and there is no matching _x partition. `
        + 'Under that layout the bare name is amonet\'s payload rather than the FireOS '
        + 'kernel, so this is not somewhere to write a kernel. Refusing.' };
    }
    return { ok: true, warn: true, layout: 'v1', target, names, reason:
      `could not identify ${target} in by-name — continuing, but it is not a partition this `
      + 'has been checked against.' };
  }

  // Step 3's precondition, kept out of runPatchBoot: rooting leaves
  // f1r30s.zip on /sdcard, and when it is gone the operator is asked for it
  // instead of being told unzip failed. Checked against the one known build
  // before it is copied, as the Magisk zip is.
  async function ensureF1r30s(c) {
    const f1Probe = `[ -f ${_F1R30S_PATH} ] && echo F1R30S=yes; echo _F1CHK`;
    const f1 = _f1r30sVerdict(await c.shell(f1Probe));
    if (f1.ran && !f1.present) {
      if (!f1r30sFile) {
        const err = new Error(
          'f1r30s.zip is not on this Echo. Choose it below and click Retry: '
          + 'the wizard copies it over. Nothing has been changed.');
        err.needsF1r30s = true;
        throw err;
      }
      const buf = await f1r30sFile.arrayBuffer();
      const hash = await _sha256Hex(buf);
      if (hash !== _F1R30S_SHA256) {
        const err = new Error(
          `"${f1r30sFile.name}" is not the f1r30s.zip this wizard was built for. `
          + `Nothing has been copied or changed. Choose the file from R0rt1z2's XDA thread.`
          + `\n\nSHA-256 ${hash}\nexpected ${_F1R30S_SHA256}`);
        err.needsF1r30s = true;
        throw err;
      }
      addLog('f1r30s.zip verified. Copying it to the Echo…');
      await c.push(_F1R30S_PATH, new Uint8Array(buf),
        pct => setProgress({ label: 'Uploading f1r30s.zip', pct }));
      setProgress(null);
      if (!_f1r30sVerdict(await c.shell(f1Probe)).present) {
        throw new Error('f1r30s.zip was sent but is not on the Echo afterwards. '
          + 'Nothing has been patched or flashed.');
      }
      setNeedF1r30s(false);
      addLog('f1r30s.zip is on the Echo.', 'ok');
    }
  }

  async function runPatchBoot(c) {
    addLog('Setting up work directories…');
    await c.shell('mkdir -p /tmp/work /tmp/bin');
    addLog('Extracting magiskboot from /sdcard/f1r30s.zip…');
    const unzipOut = await c.shell('unzip -o /sdcard/f1r30s.zip bin/magiskboot -d /tmp/ 2>&1');
    addLog(unzipOut || '(done)');
    await c.shell('chmod 755 /tmp/bin/magiskboot');
    // Read the extract back rather than trusting it (#268). `unzip` on a
    // missing archive prints "can't open" and exits non-zero, and this step
    // used to log that line and carry on — after which nothing below fails,
    // because every magiskboot call here logs its own output and ignores it.
    // The device then patches no ramdisk and comes up dead after every reboot,
    // having worked perfectly under `sh /data/local/bin/start_server.sh`.
    const bootProbe = await c.shell(
      '[ -x /tmp/bin/magiskboot ] && echo MAGISKBOOT=yes; echo _MBCHK');
    const magiskboot = _magiskbootVerdict(bootProbe);
    if (!magiskboot.ok) throw new Error(`${magiskboot.why}\n\nunzip said:\n${unzipOut || '(nothing)'}`);
    addLog('magiskboot extracted.', 'ok');

    addLog('Checking which partition the boot image lives in…');
    const probe = await c.shell(
      'd=$(readlink -f /dev/block/other-boot 2>/dev/null); echo "TARGET=$d"; '
      + 'if [ -b "$d" ]; then echo "ISBLK=yes"; else echo "ISBLK=no"; fi; '
      // The slot the BOOTLOADER picked. ro.boot.* comes from the kernel
      // cmdline LK passed, so it is true inside TWRP too — unlike the
      // ro.build.* properties, which describe the recovery ramdisk. Empty on
      // amonet v1, where other-boot answers the same question.
      + 's=$(getprop ro.boot.slot_suffix 2>/dev/null); echo "SUFFIX=$s"; '
      + 'sd=$(readlink -f /dev/block/by-name/boot$s 2>/dev/null); echo "SLOTDEV=$sd"; '
      + 'if [ -b "$sd" ]; then echo "SLOTBLK=yes"; else echo "SLOTBLK=no"; fi; '
      // Glob every boot_* rather than naming the four we expect: the payload
      // is only visible under TWRP as boot_a_amonet/boot_b_amonet, and a
      // fixed list cannot report a name it was not told to look for. Both
      // by-name directories, because amonet v2's TWRP has only the short one.
      + 'for n in /dev/block/platform/*/by-name/boot_* /dev/block/by-name/boot_*; do '
      + '[ -e "$n" ] && echo "NAME ${n##*/} $(readlink -f "$n" 2>/dev/null)"; done');
    const boot = classifyBootTarget(probe);
    if (!boot.ok) throw new Error(boot.reason);
    addLog(`  → ${boot.reason}`, boot.warn ? 'warn' : 'ok');

    // Refuse to Magisk-patch an emOS image.
    //
    // Step 1's FireOS 5 check cannot catch this and is not wrong: emOS mounts
    // FireOS's /system for bionic and tinyalsa, so build.prop reports 5.1.1
    // and an emOS device passes by that test's own logic. Patching anyway
    // bootloops it — reported and reproduced on hardware 2026-09-20.
    addLog('Checking what is in that slot…');
    const slotCmdline = await c.shell(
      `dd if=${boot.target} bs=1 skip=64 count=512 2>/dev/null | tr -d "\\000"`);
    if (isOurBootImage(slotCmdline)) {
      throw new Error(
        `${boot.target} holds an emOS boot image, not FireOS. This flow patches `
        + `it with Magisk, which produces a device that boots in a loop.\n\n`
        + `Two ways on:\n`
        + `  • To keep emOS — close this wizard and run the emOS flow instead, `
        + `which is how an emOS device is provisioned and updated.\n`
        + `  • To go back to FireOS — restore FireOS 5 the way the amonet `
        + `unlock instructions describe, then re-run this flow.\n\n`
        + `Nothing has been written; the device is exactly as you found it.`);
    }
    addLog('  → stock boot image', 'ok');

    addLog('Pulling boot image from device (10–20s)…');
    // stderr carried through rather than discarded: dd reports its record
    // counts there, and a silenced read failure used to reach magiskboot as
    // an empty file with nothing in the log to say why.
    // Every read and write below uses boot.target — the node classifyBootTarget
    // actually reached a verdict about — never /dev/block/other-boot again.
    // Re-resolving the symlink at write time means the safety check and the
    // write are asking two different questions moments apart, and the log line
    // at the flash claims boot.target either way, so a disagreement would be
    // invisible. It also made the read-back self-consistent: a wrong-but-stable
    // resolution reads back exactly what it just wrote and passes. Same reason
    // the ESPHome mac is resolved once and passed rather than derived twice,
    // and the emOS flow below already does it this way.
    const pullOut = await c.shell(`dd if=${boot.target} of=/tmp/work/boot.img bs=1048576 2>&1`);
    addLog(pullOut.trim() || '(done)');
    const bootImg = await c.pull('/tmp/work/boot.img');
    addLog(`Boot image: ${(bootImg.length / 1024 / 1024).toFixed(1)} MB`);
    // Refuse anything that is not an Android boot image before the byte-offset
    // cmdline patch below runs against it. That patch writes at a fixed header
    // offset and would happily corrupt whatever it was handed.
    const magic = new TextDecoder().decode(bootImg.slice(0, 8));
    if (magic !== 'ANDROID!') {
      throw new Error(
        `Read ${bootImg.length} bytes from ${boot.target} and it does not start with `
        + `"ANDROID!" (got "${magic.replace(/[^\x20-\x7e]/g, '.')}"). That is not a boot image, `
        + `so nothing is being patched or flashed.`);
    }

    // Escrow before anything writes (#468). The emOS flow has always handed the
    // operator the original; this flow pulled the same bytes into the page and
    // kept them only in /tmp/work, which is gone after the first reboot — the
    // moment someone finds they need it. Here rather than as a step of its own
    // because the image is already in hand, and a new step renumbers every
    // index this flow hardcodes. emosRef/emosTarget are the restore's inputs in
    // both flows.
    const md5 = await _md5Hex(bootImg);
    const serial = await _readSerial(c);
    setEmosRef({ bytes: bootImg, md5, target: boot.target, serial });
    setEmosTarget(boot.target);
    _downloadBytes(bootImg, escrowFileName('echomuse-boot-before-patch', serial, md5));
    await _recordEscrow(serial, md5, bootImg.length, 'before-patch');
    addLog(`Escrowed ${boot.target} as it is now, md5 ${md5}. A copy has been downloaded `
         + 'to your computer. KEEP IT — from TWRP it puts this partition back as it was.', 'warn');

    // Validate and transform the actual field even when magiskboot's log
    // contains "permissive": it may be a substring or follow an enforce token.
    // Only skip the write if the bounded patch leaves the image unchanged.
    const patched = patchBootCmdline(bootImg);
    const cmdlineAlreadyPermissive = patched.every((byte, i) => byte === bootImg[i]);
    // Unpack the current image for its ramdisk; the log remains diagnostic.
    addLog('Checking current boot image cmdline…');
    const probeOut = await c.shell('cd /tmp/work && /tmp/bin/magiskboot unpack boot.img 2>&1');
    addLog(probeOut || '(done)');

    let workImg = 'boot.img';
    if (cmdlineAlreadyPermissive) {
      addLog('cmdline already has androidboot.selinux=permissive — skipping cmdline patch.', 'warn');
    } else {
      addLog('Patching cmdline for SELinux permissive…');
      addLog('Pushing patched image…');
      await c.push('/tmp/work/boot_patched.img', patched, pct => setProgress({ label: 'Pushing boot image', pct }));
      setProgress(null);
      workImg = 'boot_patched.img';

      addLog('Unpacking ramdisk…');
      const unpackOut = await c.shell(`cd /tmp/work && /tmp/bin/magiskboot unpack ${workImg} 2>&1`);
      addLog(unpackOut || '(done)');
    }
    // Either branch leaves /tmp/work/ramdisk.cpio in place — the probe
    // unpack above already extracted it from boot.img when cmdline was
    // already permissive, so no second unpack is needed in that case.
    await c.shell('mkdir -p /tmp/ramdisk && cd /tmp/ramdisk && cpio -id < /tmp/work/ramdisk.cpio 2>/dev/null');

    addLog('Patching init.csm.project.rc…');
    const rcBytes  = await c.pull('/tmp/ramdisk/init.csm.project.rc');
    const existing = new TextDecoder().decode(rcBytes);
    const rcAlreadyPatched = existing.includes('service echomuse');
    if (rcAlreadyPatched) {
      addLog('Service entries already present — skipping.', 'warn');
    } else {
      await c.push('/tmp/ramdisk/init.csm.project.rc', new TextEncoder().encode(existing + _INIT_RC_APPEND));
      await c.shell('chmod 750 /tmp/ramdisk/init.csm.project.rc');
    }

    if (cmdlineAlreadyPermissive && rcAlreadyPatched) {
      addLog('Boot image already fully patched — nothing to flash.', 'ok');
      return;
    }

    addLog('Repacking ramdisk…');
    await c.shell('cd /tmp/ramdisk && find . | cpio -o -H newc > /tmp/work/ramdisk.cpio 2>/dev/null');
    const repackOut = await c.shell(`cd /tmp/work && /tmp/bin/magiskboot repack ${workImg} 2>&1`);
    addLog(repackOut || '(done)');

    addLog(`Flashing patched boot image to ${boot.names.length ? `${boot.names.join(', ')} (${boot.target})` : boot.target}…`);
    const flashOut = await c.shell(`dd if=/tmp/work/new-boot.img of=${boot.target} bs=1048576 2>&1`);
    addLog(flashOut.trim() || '(done)');

    // Read the cmdline back off the partition rather than trusting dd's exit.
    // This is the write the device has to boot from next, and a bad one costs
    // a rollback and a boot attempt to discover — the same reasoning the OTA
    // path applies to md5 before it moves a symlink.
    const readback = await c.shell(`dd if=${boot.target} bs=1 skip=64 count=512 2>/dev/null`);
    if (!readback.includes('androidboot.selinux=permissive')) {
      throw new Error(
        `Flashed the patched image to ${boot.target} but reading it back does not show the `
        + `patched cmdline. The write did not take. Do not reboot the device: it is still in `
        + `TWRP and recoverable from here.`);
    }
    addLog('Boot image flashed and verified.', 'ok');
  }

  async function runInstallMagisk(c, file) {
    addLog(`Hashing ${file.name}…`);
    const buf = await file.arrayBuffer();
    const hash = await _sha256Hex(buf);
    addLog(`SHA256: ${hash}`);
    if (hash !== _MAGISK_SHA256) {
      throw new Error(
        `Hash mismatch — expected ${_MAGISK_SHA256.slice(0, 12)}… (${_MAGISK_FILENAME}), ` +
        `got ${hash.slice(0, 12)}… for "${file.name}". Wrong file or wrong Magisk version — ` +
        `not flashing. If you've intentionally updated the Magisk build, update _MAGISK_SHA256.`
      );
    }
    addLog('Hash verified.', 'ok');
    addLog(`Pushing ${file.name} to /sdcard/…`);
    await c.push(`/sdcard/${_MAGISK_FILENAME}`, new Uint8Array(buf),
      pct => setProgress({ label: 'Uploading Magisk', pct }));
    setProgress(null);
    addLog('Installing via TWRP (this takes ~30s)…');
    const out = await c.shell(`twrp install /sdcard/${_MAGISK_FILENAME} 2>&1`);
    addLog(out || '(done)');
    if (out.toLowerCase().includes('error') || out.toLowerCase().includes('failed')) {
      throw new Error('TWRP install reported an error — check the log.');
    }
    addLog('Magisk installed.', 'ok');
  }

  async function runPreseedDb(c) {
    // Clear any leftover Magisk state from a prior root install before
    // pushing the fresh DB. This device's own logs showed magiskd
    // rejecting every su call with "sqlite3_exec: no such table" against
    // a freshly-preseeded DB — but that exact preseed code has worked on
    // many prior FRESH-device provisions, so the DB content alone isn't
    // sufficient explanation. The actual differentiator on a re-provision
    // (boot image re-patched, Magisk re-flashed, but /data NOT wiped) is
    // that /data/adb/magisk.img — Magisk's own module/data image, separate
    // from magisk.db — survives from the old install. Per Magisk's own
    // docs, magisk.img gets merged/mounted at post-fs-data before the
    // daemon handles any su request; stale state there plausibly disrupts
    // magiskd's normal first-boot DB migration, leaving an incomplete
    // preseeded DB un-migrated. Rather than rely on that being the full
    // explanation, just clear both files unconditionally — a fresh
    // provision shouldn't inherit ANY prior Magisk state, full stop, same
    // principle as wiping server_a/server_b before a fresh EchoMuse
    // install. Scoped to magisk.db + magisk.img specifically, not the
    // whole /data/adb directory — TWRP's Magisk zip install (the previous
    // step) writes Magisk's own binaries/scripts under there too, and
    // there's no reason to risk interfering with that.
    //
    // NOTE: this step runs in the TWRP shell (no reconnect happens
    // between install_magisk and preseed_db — same session throughout),
    // where the shell is already root and there's no magiskd/su to broker
    // through yet (magiskd only starts once Android actually boots). Plain
    // rm, not `su -c rm` — matches every other command in runPatchBoot/
    // runInstallMagisk, which run in this identical TWRP context.
    addLog('Clearing any pre-existing Magisk state (magisk.db, magisk.img)…');
    await c.shell('mkdir -p /data/adb');
    const rmOut = (await c.shell('rm -f /data/adb/magisk.db /data/adb/magisk.img 2>&1')).trim();
    if (rmOut) addLog(`  → ${rmOut}`);
    addLog('Cleared.', 'ok');

    addLog('Downloading magisk.db from controller…');
    const resp = await fetch(ingressPath('/api/provision/magisk_db'), { headers: { Authorization: `Bearer ${token}` } });
    if (!resp.ok) throw new Error(`Controller returned ${resp.status}`);
    const dbBytes = new Uint8Array(await resp.arrayBuffer());
    addLog(`magisk.db: ${dbBytes.length} bytes`);
    await c.push('/tmp/magisk_preseed.db', dbBytes);
    await c.shell('cp /tmp/magisk_preseed.db /data/adb/magisk.db && chmod 600 /data/adb/magisk.db');
    // Read the installed size back off the device (#267). The && above proves cp
    // returned 0, which says nothing about the bytes it copied: push() returns
    // without draining, so if the sequencing the transport relies on does not
    // hold on this run, cp reads the file before cat has flushed it and leaves
    // a 0-byte destination with the chmod still applied. Intermittent, and
    // magiskd answers it by refusing every su — which reads as a broken root,
    // on a device that is provisioned correctly in every other respect.
    // Labelled, for the same reason MAGISKBOOT=yes is: the verdict looks for
    // `DB=<n>` by name, and a bare `wc -c` prints the number alone — which
    // reads as a probe that could not measure anything, so a correctly
    // installed database would be refused on every device.
    const dbProbe = await c.shell(
      'echo "DB=$(wc -c < /data/adb/magisk.db 2>/dev/null)"; echo _DBCHK');
    const seeded = _preseedVerdict(dbProbe, dbBytes.length);
    if (!seeded.ok) throw new Error(seeded.why);
    addLog('magisk.db installed.', 'ok');
  }

  async function runReboot(c) {
    addLog('Sending reboot command…');
    expectDisconnect.current = true;
    try { await c.shell('reboot'); } catch {}
    await c.close();
    setAdb(null);
    // The old copy ("wait ~60s") made the operator responsible for guessing
    // when Android was ready, and a wrong guess used to sail straight past a
    // framework that wasn't. waitForFramework owns that question now, so the
    // only thing worth waiting for here is the device appearing over USB.
    addLog('Device rebooting to Android. Click Reconnect as soon as it appears in the USB picker — '
         + 'the wizard waits for Android to finish booting by itself.', 'warn');
    return null;
  }

  async function runReconnect() {
    const c = await _ADB.Client.requestDevice(addLog);
    c._log = msg => addLog(`  adb: ${msg}`);
    setAdb(c);
    addLog('ADB connected.', 'ok');
    return c;
  }

  // Re-establish ADB from ANY step, without running that step.
  //
  // Reconnecting used to be reachable only from the three connection steps, so
  // unplugging the cable anywhere else was unrecoverable inside the wizard:
  // the handle held in `adb` is dead, Retry hands that dead handle straight
  // back to the step, and the operator is left on a step that cannot succeed
  // with no way to get a working connection. Reported in #91 as being stuck on
  // step 9 with no way to press Retry or reach the USB picker.
  //
  // Unplugging a device is a normal thing to do when something has gone wrong,
  // so it must not be a state the wizard cannot leave.
  async function reconnectAdb() {
    setRunning(true);
    try {
      // Drop the old handle first. WebUSB will not hand out a second claim on
      // the same interface, so a stale client that still believes it is open
      // makes the picker fail with a permissions error that reads as though
      // the operator picked the wrong device.
      if (adb) { try { await adb.close(); } catch {} setAdb(null); }
      addLog('Reconnecting to the device…');
      const c = await runReconnect();
      // Say so when the device came back in the wrong mode. Without this the
      // reconnect looks like a success and the next Retry runs a TWRP step
      // against Android, or the reverse.
      const want = (crumpetDirectRef.current && STEP_MODE[step] === 'twrp')
        ? 'android' : STEP_MODE[step];
      const got  = _bannerMode(c.banner);
      if (crumpetDirectRef.current && emosRef?.serial) {
        const curSerial = await _readSerial(c);
        if (!curSerial || curSerial !== emosRef.serial) {
          crumpetDirectRef.current = false;
          addLog(`Reconnected device serial (${curSerial || 'unknown'}) does not match `
               + `escrowed crumpet (${emosRef.serial}). Re-run from step 1.`, 'error');
        }
      }
      if (want && got !== 'unknown' && got !== want) {
        addLog(`Reconnected in ${_MODE_NAME[got]}, but this step needs ${_MODE_NAME[want]} `
             + `(banner "${c.banner}").`, 'error');
        addLog('Pulling the cable powers the Dot off, and a cold boot comes up in Android.', 'warn');
        if (want === 'twrp') {
          addLog('To reach TWRP: unplug, hold mute or + (volume up), and plug back '
               + 'in with it held until the ring changes. Which button depends on '
               + 'your amonet version — R0rt1z2\'s XDA thread has it.', 'warn');
        }
      }
    } catch (e) {
      addLog(`Reconnect failed: ${e.message}`, 'error');
    }
    setRunning(false);
  }

  // The two distinct ways a too-early `pm` call fails on FireOS 5. The
  // friendly one is what you get before PMS is published; the NullPointer
  // is what you get once it IS published but has not finished initialising,
  // and it comes back as a raw stack trace out of the binder call rather
  // than anything resembling an error message. Matching only the first
  // string is why the retry path never fired on 2026-07-31.
  const _pmNotReady = (out) =>
    out.includes('Could not access the Package Manager')
    || out.includes('java.lang.NullPointerException');

  // What a `pm disable`/`pm hide` call actually said, in three outcomes.
  //
  // The distinction that matters is between pm REFUSING and pm ANSWERING that
  // the package is not there. `Unknown package: <name>` is an
  // IllegalArgumentException out of PackageManagerService: the call worked and
  // the package is simply not installed on this build. Treating that as a
  // failure is why a reporter on an image without these packages could never
  // finish the wizard, and was told to wait longer and retry, which could
  // never help (#91).
  //
  // Anything unrecognised counts as rejected rather than absent, deliberately:
  // the consequence of being wrong is continuing to WiFi with the Alexa stack
  // live, so an unfamiliar message is treated as the bad case.
  // Note the two success strings differ in shape, not just in word: `pm
  // disable` prints "new state: disabled" and `pm hide` prints "new hidden
  // state: true". Guessing at "new state: hidden" matches neither.
  const _pmVerdict = (out) => {
    if (out.includes('new state: disabled') || out.includes('hidden state: true')) return 'disabled';
    if (/Unknown package/i.test(out)) return 'absent';
    return 'rejected';
  };

  // Wait for the Android framework to be genuinely usable, and REFUSE to
  // continue if it isn't.
  //
  // The contract this owes the operator: Reconnect may be clicked the moment
  // the device shows up in the USB picker, and the wizard works out for
  // itself when Android is ready. No step downstream of here may require the
  // human to have guessed a long enough wait.
  //
  // Three lessons, the first two learned the expensive way on 2026-07-31:
  //
  //  1. `sys.boot_completed` can take far longer than 30s. The first boot
  //     after flashing a patched boot image and installing Magisk has to
  //     re-do work a normal boot doesn't, and adbd/magiskd both come up
  //     long before the system server does — so "adb connected" and even
  //     "su -c id works in 0.4s" say nothing about the framework. Poll for
  //     minutes, not seconds; the budget below assumes Reconnect was
  //     clicked at t=0 of the boot, because it is allowed to be.
  //  2. Timing out must be an ERROR, not a warning. The previous version
  //     logged "proceeding anyway" and carried on, which is how a run
  //     ended with all 11 `pm disable` and all 32 `pm hide` calls failing
  //     and both steps still reporting success. A step that cannot do its
  //     work must fail so the wizard shows Retry.
  //  3. A long wait must narrate itself. A silent poll is indistinguishable
  //     from a hung wizard, and the operator's reasonable response to a
  //     hung wizard — pull the cable, start over — is the worst available
  //     move mid-provision.
  //
  // boot_completed alone is also not sufficient evidence that the package
  // manager will answer, so probe it directly. A PMS that is published but
  // not yet initialised does not return the friendly "Could not access the
  // Package Manager" — it throws
  // `NullPointerException: ... ArrayList.size() on a null object reference`
  // out of the binder call, which no amount of retry-on-that-one-string
  // was catching.
  async function waitForFramework(c, what) {
    const TIMEOUT_MS = 600000;
    const started = Date.now();
    let boot = false, lastNote = -1, lastProbe = '', announced = false;
    setWaiting(true);
    try {
      while (Date.now() - started < TIMEOUT_MS) {
        if (!boot) boot = (await c.shell('getprop sys.boot_completed')).trim() === '1';
        if (boot) {
          // The package manager is the thing we actually need; ask it. It comes
          // up meaningfully after boot_completed on this hardware, so the flag
          // is a necessary condition, not the answer.
          // Deliberately NOT via su: this is a read, it works as the shell
          // user, and verify_root calls this before root is confirmed.
          lastProbe = (await c.shell('pm path android 2>&1')).trim();
          if (lastProbe.startsWith('package:')) {
            // Only worth a line if there was actually a wait. Every step after
            // the first re-gates (steps are individually retryable), and three
            // "Framework ready after 0s" banners per run is noise that trains
            // people to skim past the one time it matters.
            if (announced) addLog(`Framework ready after ${Math.round((Date.now() - started) / 1000)}s.`, 'ok');
            return;
          }
        }
        if (!announced) {
          announced = true;
          addLog('Waiting for Android to finish booting…');
        }
        // Heartbeat every 15s so a multi-minute wait reads as progress rather
        // than as a hang (lesson 3 above).
        const elapsed = Math.floor((Date.now() - started) / 1000);
        if (elapsed - lastNote >= 15) {
          lastNote = elapsed;
          addLog(`  [${elapsed}s] boot_completed=${boot ? '1' : '0'}`
               + (boot ? `, package manager not answering yet${lastProbe ? ` (${lastProbe.split('\n')[0]})` : ''}` : ', still booting'));
        }
        await new Promise(r => setTimeout(r, 2000));
      }
      throw new Error(
        `Android has not finished booting after 10 minutes, so ${what} cannot run. `
        + `That is long past a slow boot — check the device's light ring for a `
        + `bootloop, and click Retry once it settles.`);
    } finally {
      setWaiting(false);
    }
  }

  async function runVerifyRoot(c) {
    // Same lesson as runDisableAlexa: reconnecting over ADB just means the
    // USB/adbd link is up, not that Android has finished booting — and for
    // root specifically there's a second gate on top of that, magiskd
    // itself needs to attach and start granting su requests. A premature
    // `su -c id` here doesn't just fail cleanly: repeated permission-denied
    // calls against a magiskd that's still initialising have been observed
    // to corrupt the grant state from the preseeded magisk.db, leaving
    // root broken even on later, correctly-timed retries. Wait for both
    // gates explicitly rather than relying on a single timed attempt.
    await waitForFramework(c, 'root verification');

    // Mute the speaker before the su wait, not after.
    //
    // Amazon's OOBE announces "Hello, I'm Alexa, connect to me using the Alexa
    // app" as soon as the framework is up, and the earliest we can stop the
    // app itself is the Disable Alexa step — which is on the far side of
    // magiskd attaching, measured at 74s on a cold device. So the app cannot
    // be silenced in time, and this is an attempt to silence the speaker
    // instead: `input` needs only the shell user, and it runs the moment the
    // framework answers.
    //
    // IT DOES NOT RELIABLY WORK. Observed on hardware 2026-08-08: she talks
    // regardless. Two candidates, not yet separated — OOBE raises the volume
    // back after we lower it, or it plays on a stream `keyevent 25` does not
    // address (25 adjusts whichever stream is active, which with nothing
    // playing is not necessarily the one she uses). `dumpsys audio` while she
    // is talking settles it. It is left in because turning the volume down
    // costs nothing and may help, but the log line must not claim more than
    // that.
    //
    // Safe to leave muted. This moves Android's stream volume; EchoMuse drives
    // the codec itself and seeds its own level from `startupVolume` (85) on
    // the first config push after the reboot that ends provisioning, so the
    // device comes up audible without anything having to restore this.
    //
    // Volume-down keyevents rather than a volume API: `service call audio`
    // needs a transaction number that differs per Android release, and
    // `settings put system volume_music` is not read live by AudioService.
    // This is what pressing the button does, and it works on any release.
    addLog('Muting the speaker — the Amazon setup assistant talks during this step…');
    try {
      await c.shell('i=0; while [ $i -lt 15 ]; do input keyevent 25; i=$((i+1)); done');
      // Measured on hardware 2026-08-08: the setup assistant talks anyway. It
      // either raises the volume back or plays on a stream these keyevents do
      // not touch, and which of those it is has not been established. Say what
      // was done, not what was achieved — claiming it is muted for the rest of
      // provisioning sends someone looking for a fault when they hear her.
      addLog('  → volume turned down; the setup assistant may raise it again and talk anyway.', 'warn');
    } catch (e) {
      addLog(`  → could not mute (${e.message}) — the setup prompt may talk over the wizard.`, 'warn');
    }

    addLog('Testing su -c id… (retries until magiskd attaches)');
    let out = '';
    let rooted = false;
    const attemptStart = Date.now();
    setWaiting(true);
    try {
      for (let i = 0; i < 15; i++) {
        const callStart = Date.now();
        // The line below reports the call's duration, but only once it returns —
        // and a single su call has been observed blocking for 72s against a
        // magiskd that isn't listening yet. That was 72 seconds of a completely
        // silent wizard, which is indistinguishable from a hang. Tick while the
        // call is still in flight, so the wait is visibly a wait.
        const ticker = setInterval(
          () => addLog(`    still waiting on su (${Math.round((Date.now() - callStart) / 1000)}s)`),
          15000);
        try {
          out = await c.shell('su -c id 2>&1');
        } finally {
          clearInterval(ticker);
        }
        const callMs = Date.now() - callStart;
        // Log every attempt with timing — the previous version of this loop
        // was silent inside the loop body, so a single su -c id call that's
        // unexpectedly slow (e.g. blocking on a magiskd socket that isn't
        // listening yet, rather than failing fast with permission-denied)
        // was indistinguishable from a true hang. This makes that visible:
        // if callMs is large, the call itself is slow, not the wizard stuck.
        addLog(`  attempt ${i + 1}/15 (${(callMs / 1000).toFixed(1)}s): ${out || '(empty)'}`);
        if (out.includes('uid=0')) { rooted = true; break; }
        // If a single su call already took a while, don't add the full 2s
        // sleep on top — just move to the next attempt.
        if (callMs < 2000) await new Promise(r => setTimeout(r, 2000 - callMs));
      }
    } finally {
      setWaiting(false);
    }
    addLog(`Total wait: ${((Date.now() - attemptStart) / 1000).toFixed(0)}s.`);
    if (!rooted) throw new Error('Root not working after waiting for boot + magiskd — check Magisk install and magisk.db.');
    addLog('Root confirmed.', 'ok');
  }

  async function scanWifi(c) {
    addLog('Scanning for WiFi networks…');
    await c.shell("su -c 'svc wifi enable'");
    await new Promise(r => setTimeout(r, 2000));
    // wpa_cli on this build needs BOTH -p (socket dir, since
    // ctrl_interface=/data/misc/wifi/sockets is non-default) AND -i wlan0
    // (interface) explicitly — without -p it sometimes silently works by
    // luck of default-selecting the only non-p2p interface, but once other
    // client sockets exist in the dir (e.g. from system/smarthome
    // processes) it mis-selects one of those instead and fails with
    // "Operation not permitted". -i alone without -p fails outright with
    // "Failed to connect to non-global ctrl_ifname". Always pass both.
    await c.shell("su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 scan'");
    await new Promise(r => setTimeout(r, 3000));
    const raw = await c.shell("su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 scan_results'");
    addLog('Scan complete.');
    return parseScanResults(raw);
  }

  // Parse wpa_cli scan_results: bssid / frequency / signal / flags / ssid.
  //
  // The frequency and flags columns used to be read and thrown away, which
  // is how a WPA3 network came to look identical to a WPA2 one in the picker
  // and produced twenty seconds of SCANNING with an error that named nothing
  // (#82). They are the two facts that explain most association failures on
  // this hardware, so they are kept.
  function parseScanResults(raw) {
    const networks = [];
    for (const line of (raw || '').split('\n')) {
      // Only a transport CR is stripped, never spaces: they can be part of
      // an SSID. Tabs inside one arrive escaped, so field 5 is the whole name.
      const parts = line.replace(/\r$/, '').split('\t');
      if (parts.length < 5) continue;
      const bytes = _wpaUnescape(parts[4]);
      if (_ssidProblem(bytes)) continue;               // hidden or empty
      const ssidHex = _bytesHex(bytes);
      const ssid = _ssidText(bytes);
      const freq   = parseInt(parts[1], 10);
      const signal = parseInt(parts[2], 10);
      if (!Number.isFinite(signal)) continue;          // the header line
      const flags  = parts[3] || '';
      const band   = freq >= 4900 ? '5GHz' : (freq > 0 ? '2.4GHz' : '');

      // Keyed by the BYTES, so two names differing only where a display
      // cannot show it stay two networks.
      const existing = networks.find(n => n.ssidHex === ssidHex);
      if (!existing) {
        networks.push({ ssid, ssidHex, signal, freq, flags, bands: band ? [band] : [] });
      } else {
        // Same SSID on more than one AP or band. Keep the strongest for the
        // headline numbers, but remember every band it was seen on.
        if (band && !existing.bands.includes(band)) existing.bands.push(band);
        if (signal > existing.signal) {
          existing.signal = signal;
          existing.freq = freq;
          existing.flags = flags;
        }
      }
    }
    // Derived here rather than in the panel, so WifiPanel stays presentational
    // and the same objects can be reused by the failure diagnostics.
    for (const n of networks) {
      n.security = classifySecurity(n.flags);
      n.securityLabel = _SECURITY_LABEL[n.security] || n.security;
      n.blocker = securityBlocker(n.security);
    }
    networks.sort((a, b) => b.signal - a.signal);
    return networks;
  }

  // What can this device actually join?
  //
  // Measured on hardware (`wpa_cli get_capability key_mgmt`): NONE,
  // IEEE8021X, WPA-EAP, WPA-PSK. There is no SAE, so WPA3-Personal is not a
  // configuration problem, it is impossible on this radio — hence 'wpa3'
  // being refused outright rather than attempted. Mixed WPA2/WPA3 APs
  // advertise both and are joinable through the WPA2 half.
  function classifySecurity(flags) {
    const f = (flags || '').toUpperCase();
    const hasPsk = f.includes('WPA-PSK') || f.includes('WPA2-PSK') || f.includes('PSK');
    if (f.includes('EAP')) return 'enterprise';
    if (f.includes('SAE') && !hasPsk) return 'wpa3';
    if (hasPsk) return 'wpa2';
    if (f.includes('WEP')) return 'wep';
    return 'open';
  }

  // Why a network cannot be used, or null when it can.
  function securityBlocker(security) {
    if (security === 'wpa3') {
      return 'WPA3 only. This Dot has no SAE support, so it cannot join. '
           + 'Enable WPA2 compatibility mode on the router or hotspot.';
    }
    if (security === 'enterprise') {
      return 'Enterprise (802.1X). The wizard cannot configure this.';
    }
    if (security === 'wep') {
      return 'WEP. The wizard cannot configure this.';
    }
    return null;
  }

  // The exact bytes of the network the operator chose: from the scan when it
  // came from there (an SSID can hold bytes no display shows), otherwise the
  // UTF-8 of what they typed, which is the SSID for any name they can type.
  function ssidBytesFor(name) {
    const seen = (wifiNetworks || []).find(n => n.ssid === name);
    return seen ? _hexBytes(seen.ssidHex) : new TextEncoder().encode(name);
  }

  // Diagnose a failed association from the device's own view of the air.
  //
  // Three outcomes worth telling apart, all of which look identical in the
  // wpa_state log: the network is not on the air at all, it is there but the
  // radio cannot join it (WPA3), or it is there and joinable, which points at
  // the password or the AP rather than at us.
  async function reportWhyNoAssociation(c, ssid) {
    try {
      await c.shell("su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 scan'");
      await new Promise(r => setTimeout(r, 3000));
      const raw = await c.shell("su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 scan_results'");
      const seen = parseScanResults(raw);
      const match = seen.find(n => n.ssid === ssid);

      if (!match) {
        addLog(`"${ssid}" was not seen in a fresh scan (${seen.length} other network(s) were).`, 'warn');
        addLog('Either it is out of range, or it is hidden and the SSID is not spelled exactly right.', 'warn');
        return;
      }
      addLog(`"${ssid}" IS on the air: ${_SECURITY_LABEL[match.security] || match.security}`
           + `, ${match.bands.join(' + ') || match.freq + ' MHz'}, ${match.signal} dBm`, 'warn');
      addLog(`  flags: ${match.flags}`);
      const blocker = securityBlocker(match.security);
      if (blocker) {
        addLog(`  ${blocker}`, 'error');
      } else {
        addLog('  The Dot can join this kind of network, so the likely cause is the '
             + 'password, or the AP refusing the client.', 'warn');
      }
    } catch (e) {
      addLog(`Could not scan to diagnose: ${e.message || e}`, 'warn');
    }
  }

  async function runConfigWifi(c, ssid, psk) {
    const ssidB = ssidBytesFor(ssid || '');
    const bad = _ssidProblem(ssidB) || _pskProblem(psk);
    if (bad) throw new Error(bad);
    // The file travels base64-encoded, so no shell ever sees these values;
    // the password is written quoted, as FireOS has always had it —
    // wpa_supplicant ends a quoted passphrase at its last `"`, and
    // _pskProblem has already refused control characters.
    const ssidConf = _confSsid(ssidB);

    // What the scan said about this network, if it was picked from the list.
    const known  = (wifiNetworks || []).find(n => n.ssid === ssid);
    const security = known ? known.security : (psk ? 'wpa2' : 'open');

    const blocker = securityBlocker(security);
    if (blocker) throw new Error(`Cannot join "${ssid}": ${blocker}`);

    if (security === 'wpa2' && !psk) {
      throw new Error(`"${ssid}" needs a password.`);
    }
    if (known) {
      addLog(`Network: ${_SECURITY_LABEL[security] || security}`
           + `${known.bands.length ? ', ' + known.bands.join(' + ') : ''}`
           + `, ${known.signal} dBm`);
    } else {
      addLog(`"${ssid}" was not in the last scan — treating it as hidden.`, 'warn');
    }

    // Android 5.1's WifiAutoJoinController blocks auto-join after enough
    // "no internet" reports. Reset the persisted counter before disabling the
    // source of new reports, so an already-provisioned device recovers too.
    addLog('Resetting Android WiFi network history…');
    await c.shell('su -c "rm -f /data/misc/wifi/networkHistory.txt"');

    // On a local-only LAN every connection is flagged, so the counter grows
    // every reboot until association is suppressed (#317).
    addLog('Disabling captive portal detection (EchoMuse is local-only)…');
    await c.shell('su -c "settings put global captive_portal_detection_enabled 0"');
    const captivePortal = (await c.shell(
      'su -c "settings get global captive_portal_detection_enabled"')).trim();
    if (captivePortal !== '0') {
      throw new Error(`Captive portal detection setting read back ${captivePortal || '(empty)'}, expected 0.`);
    }
    addLog('Captive portal detection disabled (read back 0).', 'ok');

    addLog('Enabling WiFi radio…');
    await c.shell("su -c 'svc wifi enable'");
    await new Promise(r => setTimeout(r, 2000));

    // Read device identity fields from getprop rather than assuming any
    // existing wpa_supplicant.conf — this must work on a bare device that
    // never had the Alexa WiFi setup flow run.
    addLog('Reading device identity…');
    const deviceName   = await c.shell('getprop ro.product.name')          || 'echomuse';
    const manufacturer = await c.shell('getprop ro.product.manufacturer')  || 'Amazon';
    const model        = await c.shell('getprop ro.product.model')        || 'AEOBC';
    const serial       = await c.shell('getprop ro.serialno')             || await c.shell('getprop ro.boot.serialno') || 'unknown';

    // Full config replacement — single network only, no ambiguity about
    // which AP it joins. Deliberately drops any prior (e.g. Alexa-era)
    // network entries.
    const confLines = [
      'ctrl_interface=/data/misc/wifi/sockets',
      'driver_param=use_p2p_group_interface=1',
      'update_config=1',
      `device_name=${deviceName}`,
      `manufacturer=${manufacturer}`,
      `model_name=${model}`,
      `model_number=${model}`,
      `serial_number=${serial}`,
      'device_type=1-0050F204-9',
      'os_version=01020300',
      'config_methods=physical_display virtual_push_button',
      'p2p_no_group_iface=1',
      'external_sim=1',
      'wowlan_triggers=disconnect',
      'network={',
      `\t${ssidConf}`,
      // key_mgmt used to be hardcoded to WPA-PSK, which made an open network
      // unjoinable with no explanation. The device reports NONE among its
      // supported key_mgmt values, so open networks work, they were just
      // never configurable.
      ...(security === 'open'
            ? ['\tkey_mgmt=NONE']
            : [/^[0-9a-fA-F]{64}$/.test(psk) ? `\tpsk=${psk.toLowerCase()}` : `\tpsk="${psk}"`,
               '\tkey_mgmt=WPA-PSK']),
      // Always, not only for an SSID the scan missed: without it the
      // supplicant joins only a network that beacons its name, so one hidden
      // after setup is lost at the next boot.
      '\tscan_ssid=1',
      '\tpriority=1',
      '}',
      '',
    ].join('\n');

    addLog(`Writing config for "${ssid}"…`);
    // The full sequence below was hard-won on real hardware — do not
    // simplify without re-testing on device:
    //  1. chmod 770 the wifi dir — 666 strips the execute/traverse bit and
    //     makes every file inside unopenable even though file perms look fine.
    //  2. Never use a raw shell redirect (> or >>) on this mksh build —
    //     it silently fails ("can't create ... Permission denied") for
    //     reasons never fully root-caused. cp and `tee` (no -a) both work.
    //  3. rm any stale /tmp target first — tee can fail against a leftover
    //     file from a previous attempt even though it succeeds against a
    //     fresh path.
    //  4. cp from /tmp to the real path, then explicitly chown/chmod back —
    //     cp as root does not preserve the destination dir's expected
    //     wifi:wifi ownership.
    //  5. Reload via `svc wifi disable` + `svc wifi enable` (NOT raw
    //     stop/start wpa_supplicant — see the big comment further down for
    //     why). This goes through the proper Android-managed wpa_supplicant
    //     instance, which auto-associates and gets a DHCP lease on its own
    //     with no manual reconnect/dhcpcd needed.
    const b64 = btoa(unescape(encodeURIComponent(confLines)));
    await c.shell('su -c "chmod 770 /data/misc/wifi"');
    await c.shell('su -c "rm -f /tmp/wpa_supplicant.conf"');
    const T = await deviceTools(c);
    await c.shell(`su -c "echo ${b64} | ${T.base64} -d | ${T.tee} /tmp/wpa_supplicant.conf"`);

    // Verify the staged file actually has the SSID we intended — catches
    // the b64-via-shell-arg path silently mangling content before we ever
    // touch the real config.
    const staged = await c.shell('su -c "cat /tmp/wpa_supplicant.conf"');
    if (!staged.includes(ssidConf)) {
      throw new Error(`Staged config in /tmp does not contain ${ssidConf} — write failed before reaching the device. Staged content:\n${staged}`);
    }

    await c.shell('su -c "cp /tmp/wpa_supplicant.conf /data/misc/wifi/wpa_supplicant.conf"');
    await c.shell('su -c "chown wifi:wifi /data/misc/wifi/wpa_supplicant.conf"');
    await c.shell('su -c "chmod 660 /data/misc/wifi/wpa_supplicant.conf"');

    // Verify the final on-device file too — catches the cp step itself
    // failing or writing to the wrong place.
    const onDevice = await c.shell('su -c "cat /data/misc/wifi/wpa_supplicant.conf"');
    if (!onDevice.includes(ssidConf)) {
      throw new Error(`Config at /data/misc/wifi/wpa_supplicant.conf does not contain ${ssidConf} after cp — the write did not take. On-device content:\n${onDevice}`);
    }
    addLog('Config written and verified on device.', 'ok');

    addLog('Reloading WiFi via the Android framework…');
    // These two rewrite wpa_supplicant.conf out from under us. runDisableAlexa
    // neutralises both, but SmartHomeWifid has been seen running again by the
    // time we get here (a later boot trigger, or init restarting it before the
    // persist property took) — and this used to just dump the raw `ps` row and
    // carry on, which reads as a diagnostic nobody has to act on. It isn't: the
    // run where it was present spent 9s cycling DISCONNECTED/SCANNING before
    // associating, against 1s on a clean one. Kill what's there, then say so in
    // words rather than in ps columns.
    const psOut = await c.shell("su -c 'ps' | grep -iE 'wifiprofilemanager|SmartHomeWifid'");
    const found = psOut.split('\n')
      .map(l => l.trim()).filter(Boolean)
      .map(l => { const f = l.split(/\s+/); return { pid: f[1], name: (f[f.length - 1] || '').split('/').pop() }; })
      .filter(p => /^\d+$/.test(p.pid || ''));
    if (found.length === 0) {
      addLog('No WiFi config interferers running — clean.', 'ok');
    } else {
      addLog(`${found.map(p => `${p.name} (pid ${p.pid})`).join(', ')} running — `
           + `rewrites wpa_supplicant.conf, stopping…`, 'warn');
      // `kill -9` alone is not enough and was observed not holding: these are
      // init services, so init restarts them within moments and the re-check
      // finds a fresh pid. init has to be told to stop the SERVICE. The
      // service name is not guessed — it is read out of init.svc.* at
      // runtime, which is init's own record of what it is running, so this
      // survives a name differing across SKUs.
      const svcProps = await c.shell("su -c 'getprop' | grep -iE 'init\\.svc\\.(.*smarthome.*|.*wifiprofile.*)'");
      // getprop prints `[init.svc.SmartHomeWifid]: [running]`.
      const svcNames = svcProps.split('\n').map(l => {
        const m = /^\[init\.svc\.([^\]]+)\]:\s*\[(\w+)\]/.exec(l.trim());
        return m && m[2] === 'running' ? m[1] : null;
      }).filter(Boolean);
      for (const svc of svcNames) {
        await c.shell(`su -c "stop ${svc}"`);
        addLog(`  stopped init service "${svc}"`);
      }
      // Then kill whatever is still up — a service init has been told to stop
      // does not die on its own.
      for (const p of found) await c.shell(`su -c "kill -9 ${p.pid}"`);

      const still = (await c.shell("su -c 'ps' | grep -iE 'wifiprofilemanager|SmartHomeWifid'")).trim();
      if (!still) {
        addLog('Interferers stopped.', 'ok');
      } else if (svcNames.length === 0) {
        addLog('Still running, and no matching init service was found to stop — '
             + 'it will respawn. Association may be slow or the config may be overwritten.', 'warn');
      } else {
        addLog('Still running after stop+kill — association may be slow or the config overwritten.', 'warn');
      }
    }

    // IMPORTANT — found the hard way on real hardware: this device runs
    // TWO independent things that can each launch /system/bin/wpa_supplicant:
    //  1. The bare init service (`start`/`stop wpa_supplicant`) — a minimal
    //     invocation with no p2p, no overlay config, no Android control
    //     socket. This is what `stop`/`start wpa_supplicant` controls, and
    //     what our earlier kill -9-based reload was fighting with.
    //  2. The proper Android-framework-managed instance, launched by
    //     `svc wifi enable` with the FULL correct flags (wlan0 + p2p0,
    //     overlay configs, entropy file, -g@android:wpa_wlan0 abstract
    //     socket for the framework's own WifiStateMachine/WifiNative).
    // If both end up running simultaneously (e.g. because something earlier
    // called `svc wifi enable` and we separately kill -9/start the bare
    // service), they fight over the wlan0 netdev and one disables the
    // interface out from under the other — symptom: wpa_state sits at
    // DISCONNECTED then flips to INTERFACE_DISABLED and never recovers.
    // The correct reload mechanism is `svc wifi disable` + `svc wifi
    // enable` — this manages the proper framework instance exclusively,
    // and on this device it auto-associates and gets an IP via the
    // framework's own DHCP handling with NO manual reconnect or dhcpcd
    // call needed. Do not reintroduce kill -9 / raw start wpa_supplicant /
    // manual wpa_cli reconnect / manual dhcpcd here — all proven
    // unnecessary and actively harmful (causes the dual-process conflict)
    // once `svc wifi enable` is already used earlier in this function.
    await c.shell('su -c "svc wifi disable"');
    await new Promise(r => setTimeout(r, 2000));
    await c.shell('su -c "svc wifi enable"');
    await new Promise(r => setTimeout(r, 3000));

    const psCheck = await c.shell("su -c 'ps | grep /system/bin/wpa_supplicant | while read user pid rest; do echo $pid; done'");
    const pidCount = psCheck.split('\n').map(s => s.trim()).filter(Boolean).length;
    if (pidCount === 0) throw new Error('wpa_supplicant did not start after svc wifi enable — check device logcat.');
    if (pidCount > 1) throw new Error(`Multiple wpa_supplicant processes running (${pidCount}) — the bare init service and the framework instance are both up and will conflict. Check for a stray "start wpa_supplicant" call.`);
    addLog(`wpa_supplicant running (1 process, pid ${psCheck.trim()}).`, 'ok');

    addLog('Waiting for association (up to 20s)…');
    let associated = false;
    let lastStatus = '';
    for (let i = 0; i < 20; i++) {
      await new Promise(r => setTimeout(r, 1000));
      lastStatus = await c.shell("su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 status'");
      const stateMatch = lastStatus.match(/wpa_state=(\S+)/);
      addLog(`  [${i+1}s] wpa_state=${stateMatch ? stateMatch[1] : '?'}`);
      if (lastStatus.includes('wpa_state=COMPLETED')) { associated = true; break; }
    }
    if (!associated) {
      // Say what the radio can actually see. Without this the log ends on
      // twenty identical SCANNING lines and a status block naming nothing
      // that would explain them, which is precisely how #82 arrived: correct
      // config, verified on device, no interferers, and no clue.
      await reportWhyNoAssociation(c, ssid);
      throw new Error(`Did not associate to "${ssid}" within 20s. Last status:\n${lastStatus}`);
    }
    addLog('Associated.', 'ok');

    addLog('Waiting for IP address (up to 20s)…');
    for (let i = 0; i < 20; i++) {
      await new Promise(r => setTimeout(r, 1000));
      const ip = await c.shell("su -c 'ip addr show wlan0 | grep \"inet \" | while read proto addr rest; do echo ${addr%/*}; done'");
      if (ip && /\d+\.\d+\.\d+\.\d+/.test(ip)) {
        addLog(`Connected! IP: ${ip}`, 'ok');
        return;
      }
    }
    throw new Error(`Associated to "${ssid}" but did not get an IP within 20s. Check device logcat for DHCP issues.`);
  }

  // "Skip (already connected)" used to mark the step done and advance, having
  // asked the device nothing. The button makes a claim about the device, and
  // the claim is testable with the same wpa_cli the step itself waits on — so
  // test it. Skipping on a device that is not actually associated provisions a
  // Dot that then never reaches the controller, and the wizard's transcript
  // says WiFi was fine.
  async function skipWifiIfConnected() {
    setRunning(true);
    try {
      const status = await adb.shell(
        "su -c 'wpa_cli -p /data/misc/wifi/sockets -i wlan0 status' 2>&1");
      const state = (status.match(/wpa_state=(\S+)/) || [])[1];
      if (state !== 'COMPLETED') {
        addLog(`Not skipping: the device reports wpa_state=${state || 'nothing readable'}, `
             + 'so it is not on a network. Pick one above and join it.', 'error');
        return;
      }
      const ssidRaw = (status.match(/^ssid=(.+)$/m) || [])[1];
      const ssid = ssidRaw ? _ssidText(_wpaUnescape(ssidRaw.replace(/\r$/, ''))) : null;
      const ip   = (await adb.shell(
        "su -c 'ip addr show wlan0 | grep \"inet \" | while read proto addr rest; do echo ${addr%/*}; done'")).trim();
      if (!/\d+\.\d+\.\d+\.\d+/.test(ip)) {
        addLog(`Not skipping: associated to "${ssid || '?'}" but with no IP address, `
             + 'so nothing can reach the controller.', 'error');
        return;
      }
      addLog(`Already connected to "${ssid || '?'}" (${ip}) — skipping WiFi setup.`, 'ok');
      markStep(10, 'done');
      setStep(11);
    } catch (e) {
      addLog(`Could not confirm the device is already connected: ${e.message}`, 'error');
    } finally {
      setRunning(false);
    }
  }

  async function runDisableAlexa(c) {
    // `su -c id` succeeding (the previous step) only confirms Magisk/root
    // is up — it does NOT mean the Android framework has finished booting.
    // Found on hardware: pm disable calls made too early fail with
    // "Could not access the Package Manager. Is the system running?" for
    // the first several packages, then start succeeding once the system
    // server catches up mid-loop. sys.boot_completed=1 is the actual
    // readiness signal for the package manager being available — but it is
    // necessary, not sufficient, so waitForFramework also probes pm itself.
    await waitForFramework(c, 'disabling the Alexa stack');

    // Silence the out-of-box setup assistant FIRST, before the main loop.
    //
    // A fresh device boots straight into Amazon's OOBE: it announces "Hello,
    // I'm Alexa, connect to me using the Alexa app" out loud and spins an
    // amber ring, and it keeps doing both for the whole provisioning session.
    // It is loud, it is confusing next to a wizard that is clearly already
    // talking to the device, and it invites someone to go and complete Amazon
    // setup on a device being taken off Amazon.
    //
    // It was previously only `pm hide`d in the debloat step — which is both
    // later and insufficient, since hiding does not stop a running instance.
    // Killing it needs all three of these: stop it now, stop it being
    // relaunched by the framework, and stop it being re-triggered by the
    // "device not provisioned" flags it keys off.
    const OOBE = 'com.amazon.echo.csm.oobe';
    addLog('Silencing the Amazon setup assistant (the amber ring and the "connect using the Alexa app" prompt)…');
    // Order matters: mark setup done first, so nothing relaunches it in the
    // gap between force-stop and disable.
    for (const s of ['put global device_provisioned 1', 'put secure user_setup_complete 1']) {
      await c.shell(`su -c 'settings ${s}' 2>&1`);
    }
    await c.shell(`su -c 'am force-stop ${OOBE}' 2>&1`);
    const oobeDisable = (await c.shell(`su -c 'pm disable ${OOBE}' 2>&1`)).trim();
    // force-stop is a no-op against a PERSISTENT app (the same lesson whad
    // taught in the debloat list), so check and kill directly rather than
    // assuming it worked.
    const oobePids = (await c.shell(`su -c 'ps' | grep -F ${OOBE} | grep -v grep`))
      .split('\n').map(l => l.trim().split(/\s+/)[1]).filter(p => /^\d+$/.test(p || ''));
    for (const pid of oobePids) await c.shell(`su -c "kill -9 ${pid}"`);
    const oobeLeft = (await c.shell(`su -c 'ps' | grep -F ${OOBE} | grep -v grep`)).trim();
    const oobeVerdict = _pmVerdict(oobeDisable);
    addLog(`  → ${oobeVerdict === 'disabled' ? 'disabled'
                : oobeVerdict === 'absent'   ? 'not installed on this build'
                : (oobeDisable || 'no output')}`
         + `, ${oobePids.length} running process(es) killed`
         + (oobeLeft ? ', still running, it will stop at the reboot that ends provisioning' : ''),
           oobeLeft || oobeVerdict === 'rejected' ? 'warn' : 'ok');

    let disabled = 0, absent = 0, rejected = 0;
    for (const pkg of _ALEXA_PKGS) {
      addLog(`Disabling ${pkg}…`);
      let out = await c.shell(`su -c 'pm disable ${pkg}' 2>&1`);
      if (_pmNotReady(out)) {
        // Still not ready despite the gate above — give it a moment and retry once.
        addLog('  Package Manager not ready yet, waiting 3s and retrying…', 'warn');
        await new Promise(r => setTimeout(r, 3000));
        out = await c.shell(`su -c 'pm disable ${pkg}' 2>&1`);
      }
      const verdict = _pmVerdict(out);
      if (verdict === 'disabled') disabled++;
      else if (verdict === 'absent') absent++;
      else rejected++;
      addLog(`  → ${verdict === 'absent' ? 'not installed on this build' : (out.trim() || 'ok')}`,
             verdict === 'disabled' ? undefined : 'warn');
    }
    // Three outcomes, not two.
    //
    // The original check counted successes and nothing else, so "every package
    // is absent from this build" and "the package manager rejected every call"
    // produced the same fatal error and the same advice, which is to wait
    // longer and retry. On a device whose image genuinely lacks these packages
    // that advice can never work and the wizard can never be completed (#91).
    //
    // `Unknown package` is an IllegalArgumentException out of PackageManager:
    // pm answered, and the answer was that the package is not installed. That
    // is not a failure, it is a different SKU or build.
    if (rejected > 0 && disabled === 0) {
      throw new Error(
        `The package manager rejected ${rejected} of ${_ALEXA_PKGS.length} calls and disabled none. `
        + `Do NOT continue to WiFi: the Alexa stack may still be running and will phone home. `
        + `Give the device longer to boot and click Retry.`);
    }
    if (disabled === 0 && absent === _ALEXA_PKGS.length) {
      // Nothing to disable, and pm said so cleanly for every one. Continuing
      // is correct, but say plainly what was concluded rather than ticking
      // the step green in silence — this is an image nobody here has seen.
      addLog(`None of the ${_ALEXA_PKGS.length} Alexa packages are installed on this `
           + `build — nothing to disable.`, 'warn');
    } else {
      addLog(`${disabled} disabled, ${absent} not installed on this build.`,
             disabled ? 'ok' : 'warn');
    }

    // pm disable on com.amazon.device.smarthome.adapters.wifi does NOT stop
    // /system/bin/SmartHomeWifid — it's launched directly by init via
    // /init.smarthome.rc's property-trigger chain (wifi.launch reaching
    // "111"), independent of the Android package manager. That trigger
    // chain only fires once persist.wifi.migrate.complete=1 — clearing it
    // prevents wifi.launch from ever reaching "111", so SmartHomeWifid
    // never starts. This is a persist. property so it survives reboots;
    // proven on hardware to durably stop the interference.
    addLog('Clearing wifi migration flag to prevent SmartHomeWifid from starting…');
    await c.shell('su -c "setprop persist.wifi.migrate.complete 0"');
    const check = await c.shell('su -c "getprop persist.wifi.migrate.complete"');
    addLog(`  → persist.wifi.migrate.complete=${check.trim()}`);

    // SmartHomeWifid may already be running from this boot (started before
    // we cleared the property) — kill it now rather than waiting for next
    // reboot, since the wizard proceeds straight to WiFi config next.
    const smartHomeWifidPid = (await c.shell("su -c 'ps | grep /system/bin/SmartHomeWifid | while read user pid rest; do echo $pid; done'")).trim();
    if (smartHomeWifidPid) {
      addLog(`Killing already-running SmartHomeWifid (pid ${smartHomeWifidPid})…`);
      await c.shell(`su -c "kill -9 ${smartHomeWifidPid}"`);
    }

    addLog('Alexa stack disabled.', 'ok');
  }

  async function runDebloat(c) {
    // Two halves, mirroring the recipe proven on the Lounge device
    // (2026-07-15, −130MB RAM / cpu_avg −2-3pp, no voice regressions):
    //  1. `pm hide` the non-essential Amazon packages. Hide, NOT disable —
    //     FireOS 5 ignores `pm disable` for PERSISTENT system apps and
    //     starts them at boot anyway; hide sticks across reboots.
    //  2. Install a Magisk service.d boot script that re-stops the
    //     init-launched native daemons every boot (`stop` doesn't persist,
    //     and they aren't packages so pm can't touch them). It takes effect
    //     from the next boot — the wizard's final step reboots the device,
    //     so a fresh provision comes up fully debloated.
    // Both payloads come from the controller (device_payloads/) so the
    // package list and daemon set can be tuned without touching this code.
    const pkgResp = await fetch(ingressPath('/api/provision/debloat_packages'), { headers: { Authorization: `Bearer ${token}` } });
    if (!pkgResp.ok) throw new Error(`Controller returned ${pkgResp.status} fetching debloat package list.`);
    const { packages } = await pkgResp.json();

    // Re-gate rather than trusting the previous step: steps are individually
    // retryable, so this one can be entered on its own after a reconnect.
    await waitForFramework(c, 'debloat');

    addLog(`Hiding ${packages.length} packages…`);
    let hidden = 0, absentPkgs = 0, rejectedPkgs = 0;
    for (const pkg of packages) {
      let out = (await c.shell(`su -c 'pm hide ${pkg}' 2>&1`)).trim();
      if (_pmNotReady(out)) {
        await new Promise(r => setTimeout(r, 3000));
        out = (await c.shell(`su -c 'pm hide ${pkg}' 2>&1`)).trim();
      }
      // pm hide prints "Package <pkg> new hidden state: true" on success; a
      // package absent from this build answers `Unknown package`, which is pm
      // working, not pm refusing. The list spans SKU variants by design, so
      // absences are expected here even more than in the Alexa step.
      const verdict = _pmVerdict(out);
      if (verdict === 'disabled') hidden++;
      else if (verdict === 'absent') absentPkgs++;
      else rejectedPkgs++;
      addLog(`  ${pkg} → ${verdict === 'disabled' ? 'hidden'
                         : verdict === 'absent'   ? 'not installed on this build'
                         : (out || 'no output')}`,
             verdict === 'disabled' ? undefined : 'warn');
    }
    // Same three outcomes as the Alexa step, and the same reason: counting
    // only successes made "this build does not carry these packages"
    // indistinguishable from "pm is broken", and only the second is worth
    // stopping for (#91).
    if (rejectedPkgs > 0 && hidden === 0) {
      throw new Error(
        `The package manager rejected ${rejectedPkgs} of ${packages.length} calls and hid none. `
        + `Give the device longer to boot and click Retry.`);
    }
    addLog(`${hidden}/${packages.length} packages hidden`
         + (absentPkgs ? `, ${absentPkgs} not installed on this build.` : '.'),
           hidden ? 'ok' : 'warn');

    addLog('Installing boot-time daemon-stop script (Magisk service.d)…');
    const scrResp = await fetch(ingressPath('/api/provision/debloat_script'), { headers: { Authorization: `Bearer ${token}` } });
    if (!scrResp.ok) throw new Error(`Controller returned ${scrResp.status} fetching debloat script.`);
    const script = await scrResp.text();
    // Same push-then-cp pattern as start_server.sh: nothing executes the
    // script this boot, so push() is safe (no "Text file busy" risk).
    const svcDir = '/sbin/.core/img/.core/service.d';
    await c.push('/sdcard/echomuse-debloat.sh', new TextEncoder().encode(script));
    await c.shell(`su -c 'mkdir -p ${svcDir} && cp /sdcard/echomuse-debloat.sh ${svcDir}/echomuse-debloat.sh && chmod 755 ${svcDir}/echomuse-debloat.sh'`);
    const listing = (await c.shell(`su -c 'ls ${svcDir}' 2>&1`)).trim();
    if (!listing.includes('echomuse-debloat.sh')) {
      throw new Error(`Debloat script install verification failed — ${svcDir} contains: "${listing}". Is Magisk mounted (/sbin/.core present)?`);
    }
    addLog('Debloat applied — daemon stops take effect on the post-install reboot.', 'ok');
  }

  async function runInstallEchoMuse(c, file, useLatest) {
    let buf;
    if (useLatest) {
      addLog('Fetching latest EchoMuse build from controller…');
      // Confirmed against em_api.py: /api/provision/latest_binary streams
      // the binary itself (distinct from /api/releases/latest, which only
      // returns {version, url} metadata). Server-side download from
      // GitHub via the same _get_cached_release()/_fetch_binary() the OTA
      // pipeline uses — needed because a freshly-flashed device isn't in
      // _devices yet, so /api/devices/{id}/update (which requires a live
      // WebSocket session) isn't usable at this point in the wizard.
      const resp = await fetch(ingressPath('/api/provision/latest_binary'), { headers: { Authorization: `Bearer ${token}` } });
      if (!resp.ok) throw new Error(`Controller returned ${resp.status} fetching latest binary.`);
      buf = await resp.arrayBuffer();
      const ver = resp.headers.get('X-Release-Version');
      addLog(`Latest build${ver ? ` (${ver})` : ''}: ${(buf.byteLength/1024/1024).toFixed(1)} MB`);
    } else {
      addLog(`Pushing ${file.name} to /sdcard/server_new…`);
      buf = await file.arrayBuffer();
    }
    const verdict = _serverBinaryVerdict(buf);
    if (!verdict.ok) throw new Error(`${verdict.reason} Nothing has been installed.`);
    await c.push('/sdcard/server_new', new Uint8Array(buf),
      pct => setProgress({ label: 'Uploading binary', pct }));
    setProgress(null);

    // Wipe any pre-existing install before writing fresh. A device that's
    // been through OTA before (or a previous, possibly-failed, wizard run)
    // can have server, server_a, AND server_b all present — OTA's slot
    // logic deliberately keeps the inactive slot around for rollback, but
    // that's the wrong default for a fresh provision: there's no good
    // "previous version" here, and leaving stale state behind is exactly
    // what let the GitHub-install bug silently keep an old dev build in
    // place. Each step is checked individually rather than && chained —
    // that's what let the original bug stay silent in the first place.
    addLog('Clearing any pre-existing EchoMuse install…');
    await c.shell('su -c "mkdir -p /data/local/bin"');
    const rmOut = (await c.shell('su -c "rm -f /data/local/bin/server /data/local/bin/server_a /data/local/bin/server_b" 2>&1')).trim();
    if (rmOut) addLog(`  → ${rmOut}`);
    // Confirm the symlink itself is gone — readlink is already proven on
    // this device (the OTA pipeline's slot detection relies on it, always
    // with 2>/dev/null, never 2>&1). Confirmed on hardware: readlink on a
    // missing target prints an error message rather than returning truly
    // empty output, so capturing stderr here would corrupt the "empty
    // means gone" check below. Discard stderr instead, matching the
    // existing proven pattern in em_api.py exactly.
    // The sentinel is what separates "the symlink is gone" from "su could not
    // run", which discarded stderr renders identical — and the second answer
    // read as success, so a run where every su failed still logged "Cleared."
    // and went on to install nothing (measured 2026-09-06). echo and readlink
    // are both already proven on this device.
    const clearProbe = await c.shell(
      'su -c "readlink /data/local/bin/server; echo _CLEARCHK" 2>/dev/null');
    if (!clearProbe.includes('_CLEARCHK')) {
      throw new Error('Could not confirm the install was cleared — the check '
        + 'produced no output at all, so "su" is not working on this device '
        + 'rather than the symlink being gone. Retry the previous step.');
    }
    const linkAfterClear = clearProbe.replace('_CLEARCHK', '').trim();
    if (linkAfterClear) {
      throw new Error(`Failed to clear pre-existing install — /data/local/bin/server still links to "${linkAfterClear}" after rm. Check permissions/mount state with "su -c mount" before retrying.`);
    }
    // Deliberately NOT separately checking that server_a/server_b are
    // gone via `ls`, `test -f`, or c.pull()/cat: readlink above just
    // demonstrated that this device's toolbox/mksh emits error TEXT for
    // a missing target rather than empty output, on a command this
    // codebase already trusted to behave the "normal" way. cat is a
    // strong candidate to do the same (`cat: ...: No such file`), which
    // would leak into c.pull()'s captured output and make this check
    // false-positive on a perfectly clean device — turning a working
    // provision into a hard abort, which is worse than the silent-stale
    // bug this whole block exists to fix. The rm output above is already
    // logged for visibility, and the install verification below checks
    // server_a's PRESENCE with correct content after the fresh write —
    // checking something exists with known content is safe to verify;
    // checking something doesn't exist, on this device, has already
    // proven not to be straightforward. If rm silently failed on a
    // locked/mounted-readonly server_a, the subsequent cp in the install
    // step would either overwrite it (fine) or fail loudly and get
    // caught by that verification anyway.
    addLog('Cleared.', 'ok');

    // The console password record goes with the binary, and it is the one
    // piece of state here that belongs to a PREVIOUS OWNER rather than to
    // this device.
    //
    // It lives on /data (config.ConsolePasswordPath), which a boot-partition
    // write leaves alone, so a device moved between EchoMuse deployments
    // arrives carrying the old operator's password — and emOS's init puts
    // that in front of the console before handing over a shell. The new
    // owner, holding the device and its cable, is locked out of it by
    // somebody who no longer has either.
    //
    // Deleting it is not a weakening: the feature's threat model already
    // excludes physical access ("a nod to security, not Fort Knox" — anyone
    // holding the device deletes this file from TWRP), and this code IS in
    // TWRP with /data mounted. What it protects is the PASSWORD, which the
    // owner has probably reused, and that argument is unaffected by removing
    // the record from hardware being handed on.
    //
    // Safe because it is restored automatically: em_controller pushes the
    // whole effective config on every connect, not only when it changes
    // (`send_control({"type": "config", **config})`), and the device's
    // WriteConsolePassword writes it back. So the gap is provisioning-to-
    // first-connect, with the operator holding the cable.
    //
    // It also unbroke the emOS wizard, which drives the serial console at
    // steps 8 and 9 and had no way past a password prompt — it sent
    // `uname -a` into the gate and reported that the console "did not
    // answer", pointing the operator at the boot, the flash and the image
    // rather than at a login (2026-09-09).
    addLog('Clearing console password and timeout from the previous install…');
    const pwRm = (await c.shell(
      'su -c "rm -f /data/local/etc/echomuse/console.pw '
      + '/data/local/etc/echomuse/console.timeout" 2>&1')).trim();
    if (pwRm) addLog(`  → ${pwRm}`);
    const pwProbe = await c.shell(
      'su -c "cat /data/local/etc/echomuse/console.pw; echo _PWCHK" 2>/dev/null');
    if (!pwProbe.includes('_PWCHK')) {
      throw new Error('Could not confirm the console password was cleared — '
        + 'the check produced no output at all, so "su" is not working rather '
        + 'than the record being gone. Retry the previous step.');
    }
    if (pwProbe.replace('_PWCHK', '').trim()) {
      throw new Error('The console password record is still present after rm. '
        + 'A device provisioned with it in place will ask for the previous '
        + "owner's password on its serial console. Check mount state with "
        + '"su -c mount" before retrying.');
    }
    addLog('  → cleared; the controller re-applies it when the device connects', 'ok');

    addLog('Installing to /data/local/bin/ (A slot)…');
    // Each step checked individually instead of && chained — the original
    // bug here was a chained mkdir/cp/chmod/ln with no stderr capture and
    // no output check, so a silent cp/ln failure (disk full, permission,
    // anything) would short-circuit the chain before ln -sf ran. With the
    // directory now guaranteed empty above, a partial failure here is
    // unambiguous: if cp fails, server_a simply won't exist, and the
    // verification below catches it precisely rather than guessing.
    const cpOut = (await c.shell('su -c "cp /sdcard/server_new /data/local/bin/server_a" 2>&1')).trim();
    if (cpOut) addLog(`  → cp: ${cpOut}`);
    const chmodOut = (await c.shell('su -c "chmod 755 /data/local/bin/server_a" 2>&1')).trim();
    if (chmodOut) addLog(`  → chmod: ${chmodOut}`);
    const lnOut = (await c.shell('su -c "ln -sf server_a /data/local/bin/server" 2>&1')).trim();
    if (lnOut) addLog(`  → ln: ${lnOut}`);

    // Verify the symlink actually points where we just told it to, and
    // that the bytes on disk match what we pushed. Deliberately NOT using
    // `wc -c` or any other shell tool here that hasn't already been
    // proven on this device — this device has burned multiple sessions on
    // assumed-present tools turning out missing (awk/cut/head/printf/
    // which all confirmed absent), and a verification step that throws a
    // false positive because of a missing tool is worse than no
    // verification at all. c.pull() is already proven (it's how every
    // other pull in this wizard works), so reuse it for the size check
    // instead of trusting a new shell command's availability.
    const linkTarget = (await c.shell('su -c "readlink /data/local/bin/server" 2>/dev/null')).trim();
    if (linkTarget !== 'server_a') {
      throw new Error(`Install verification failed: /data/local/bin/server points to "${linkTarget || '(empty — symlink missing)'}", expected "server_a". The cp/ln chain likely failed — check the install output above and free space on /data with "su -c df".`);
    }
    const installedBytes = await c.pull('/data/local/bin/server_a');
    if (installedBytes.length !== buf.byteLength) {
      throw new Error(`Install verification failed: /data/local/bin/server_a is ${installedBytes.length.toLocaleString()} bytes on device, expected ${buf.byteLength.toLocaleString()}. The copy likely failed or was truncated — check free space on /data.`);
    }
    addLog(`Verified: server → server_a (${installedBytes.length.toLocaleString()} bytes, matches pushed binary).`, 'ok');

    addLog('Fetching startup script from controller…');
    const resp2 = await fetch(ingressPath('/api/provision/start_script'), { headers: { Authorization: `Bearer ${token}` } });
    if (!resp2.ok) throw new Error(`Controller returned ${resp2.status}`);
    const script = await resp2.text();
    // Same "Text file busy" risk as wificfg.sh — push + immediate chmod/exec
    // can race with the cat process. start_server.sh isn't executed
    // immediately here (only copied), so push() is safe for this one.
    await c.push('/sdcard/start_server.sh', new TextEncoder().encode(script));
    const scriptOut = (await c.shell("su -c 'cp /sdcard/start_server.sh /data/local/bin/start_server.sh && chmod 755 /data/local/bin/start_server.sh' 2>&1")).trim();
    if (scriptOut) addLog(`  → ${scriptOut}`);
    // The binary above is verified byte for byte and this was not checked at
    // all — and this is the file init actually executes, so a device with a
    // perfect binary and no start script never runs EchoMuse and says nothing
    // about why. md5 rather than a cat comparison: the shell mangles line
    // endings and the OTA path already treats md5 as the only definition of a
    // successful transfer.
    const scriptWant = await _md5Hex(new TextEncoder().encode(script));
    const tools = await deviceTools(c);
    const scriptGot  = (await c.shell(
      `su -c '${tools.md5sum} /data/local/bin/start_server.sh' 2>/dev/null`)).trim().split(/\s+/)[0];
    if (scriptGot !== scriptWant) {
      throw new Error('Startup script install verification failed — '
        + `/data/local/bin/start_server.sh reads ${scriptGot || 'unreadable'}, expected `
        + `${scriptWant}. Without it the device will never start EchoMuse.`);
    }
    addLog('EchoMuse installed.', 'ok');

    // Device-link TLS credentials — pushed pre-first-contact so the very
    // first connection this device ever makes to the controller is wss +
    // token-authenticated. The controller mints the token against the
    // serial (a pending device row is created if needed; approval flow is
    // unchanged). A 503 means this controller has no TLS listener
    // (cryptography package missing) — provision proceeds plain, and the
    // device can be paired later.
    addLog('Fetching device-link TLS credentials…');
    const serial = (await c.shell('getprop ro.serialno')).trim();
    if (!serial) {
      addLog('Could not read device serial — skipping TLS credential install.', 'warn');
    } else {
      const tlsResp = await fetch(ingressPath('/api/provision/tls_credentials'), {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
        body: JSON.stringify({ device_id: serial }),
      });
      if (tlsResp.status === 503) {
        addLog('Controller has no TLS listener — device will connect over plain ws.', 'warn');
      } else if (!tlsResp.ok) {
        throw new Error(`Controller returned ${tlsResp.status} fetching TLS credentials.`);
      } else {
        const creds = await tlsResp.json();
        await c.push('/sdcard/em-ca.pem', new TextEncoder().encode(creds.ca_pem));
        await c.push('/sdcard/em-token', new TextEncoder().encode(creds.token));
        await c.shell(`su -c 'mkdir -p ${creds.dir} && cp /sdcard/em-ca.pem ${creds.dir}/ca.pem && cp /sdcard/em-token ${creds.dir}/token && chmod 644 ${creds.dir}/ca.pem && chmod 600 ${creds.dir}/token && rm -f /sdcard/em-ca.pem /sdcard/em-token'`);
        const tlsListing = (await c.shell(`su -c 'ls ${creds.dir}' 2>&1`)).trim();
        if (!tlsListing.includes('ca.pem') || !tlsListing.includes('token')) {
          throw new Error(`TLS credential install verification failed — ${creds.dir} contains: "${tlsListing}".`);
        }
        addLog('TLS credentials installed — device will connect over wss.', 'ok');
      }
    }

    // The fleet's controller address list (Config → Advanced), written as it
    // stands now. The provisioning controller is the source of truth (Wil,
    // 2026-09-24): with no list set, ANY controller.json is removed, hand
    // written or not. emOS keeps /data across a re-provision, so a file from a
    // previous deployment survives to here, and one with "mdns": false and a
    // dead address leaves the device unable to find this controller at all.
    const epResp = await fetch(ingressPath('/api/provision/controller_endpoints'), {
      headers: { Authorization: `Bearer ${token}` },
    });
    if (!epResp.ok) {
      throw new Error(`Controller returned ${epResp.status} fetching the controller address list.`);
    }
    const ep = await epResp.json();
    if (ep.content) {
      addLog('Writing the controller address list…');
      await c.push('/sdcard/em-controller.json', new TextEncoder().encode(ep.content));
      await c.shell(`su -c 'mkdir -p /data/local/etc/echomuse && cp /sdcard/em-controller.json ${ep.path} && chmod 644 ${ep.path}; rm -f /sdcard/em-controller.json'`);
      const epTools = await deviceTools(c);
      const epGot = (await c.shell(`su -c '${epTools.md5sum} ${ep.path}' 2>/dev/null`)).trim().split(/\s+/)[0];
      if (epGot !== ep.md5) {
        throw new Error(`Controller address list install verification failed — ${ep.path} reads `
          + `${epGot || 'unreadable'}, expected ${ep.md5}.`);
      }
      addLog('Controller address list installed — tried before mDNS.', 'ok');
    } else {
      const old = (await c.shell(`su -c 'cat ${ep.path}' 2>/dev/null`)).trim();
      const epOut = (await c.shell(
        `su -c 'rm -f ${ep.path}; [ -e ${ep.path} ] || echo GONE'`)).trim();
      if (!/GONE/.test(epOut)) {
        throw new Error(`Could not remove ${ep.path} — it would send this device to another controller's addresses.`);
      }
      if (old.startsWith('{')) addLog(`  removed a controller address list from a previous setup: ${old}`, 'warn');
    }

    // A wpa_supplicant.conf that at least declares a control socket, written
    // only if the device does not already have one.
    //
    // emOS starts wpa_supplicant with -c/data/misc/wifi/wpa_supplicant.conf
    // (init.c) and the CONTROL SOCKET comes from ctrl_interface inside that
    // file — so with no file the supplicant exits immediately, creates no
    // socket, and every wpa_cli fails with "Failed to connect to non-global
    // ctrl_ifname". That includes init's own `reassociate` nudge, which is
    // what association depends on here, so the device sits at boot stage 11
    // for ever with the ring throbbing at position 12.
    //
    // The emOS flow never wrote one: WiFi moved to the END of that flow, to be
    // configured over the console against emOS's own supplicant — which
    // presumes a supplicant that is running. It is a chicken and egg, and it
    // only stayed hidden because EFF had been through the FireOS WiFi step
    // first and crossed to emOS carrying its conf on /data. A device that goes
    // straight to emOS has never had one. Measured on 3611NF 2026-09-06:
    // wpa_supplicant and wpa_cli both zombies, sockets/ empty, no conf.
    //
    // Step 4 rather than step 9 because /data is writable here and this is
    // before the flash, so the FIRST emOS boot comes up with a socket instead
    // of needing a console rescue.
    //
    // NEVER overwritten. A device that has been through the FireOS WiFi step
    // has a conf with real networks in it, and clobbering that would take the
    // device off the air — the skeleton is a floor, not a template.
    addLog('Checking the WiFi supplicant config…');
    const wpaConf = '/data/misc/wifi/wpa_supplicant.conf';
    const wpaOut = (await c.shell(
      `su -c 'mkdir -p /data/misc/wifi/sockets; `
      + `if [ -f ${wpaConf} ]; then echo KEPT; else `
      + `  { echo ctrl_interface=/data/misc/wifi/sockets; echo update_config=1; } > ${wpaConf} `
      + `  && echo WROTE; fi; `
      // uid/gid 1010 is "wifi" — numeric because TWRP's passwd database does
      // not necessarily carry Android's names, and the supplicant runs as that
      // user (confirmed in ps on the device).
      + `chown -R 1010:1010 /data/misc/wifi 2>/dev/null; `
      + `chmod 660 ${wpaConf} 2>/dev/null; `
      + `grep -c ctrl_interface ${wpaConf}' 2>&1`)).trim();
    if (/WROTE/.test(wpaOut)) {
      addLog('  wrote a minimal wpa_supplicant.conf — emOS needs one to open '
           + 'its control socket');
    } else if (/KEPT/.test(wpaOut)) {
      addLog('  existing wpa_supplicant.conf left alone');
    }
    // The last line is grep -c: a config with no ctrl_interface produces no
    // socket just as surely as no config at all, and that is worth saying now
    // rather than discovering it at stage 11.
    if (!/(^|\n)[1-9]\d*$/.test(wpaOut)) {
      addLog(`  WARNING: ${wpaConf} declares no ctrl_interface, so emOS will `
           + 'not be able to configure WiFi. Output was: ' + wpaOut.replace(/\n/g, ' | '), 'warn');
    }
    // NO reboot here. This step used to end the wizard, so it rebooted, closed
    // the connection and cleared `adb` — and when the wake word asset step was
    // appended after it, that step's auto-run gate (`&& adb`) was false, so it
    // silently never fired and the wizard just sat on it. The finishing reboot
    // belongs to whichever step is genuinely last; it now lives in
    // runInstallOwwAssets. Anything added after that must move it again.
    addLog(isEmos
      ? 'Staying in recovery — the wake word assets install next, then emOS is built and flashed.'
      : 'Staying connected — the wake word assets install next, then the device reboots.');
  }

  // ── emOS flow ─────────────────────────────────────────────────────────────

  // TWRP is root already but it is not Android, and the install steps below
  // are shared with the FireOS flow, which assumes both `su` and `/sdcard`.
  // Rather than rewrite two long, proven functions for a second environment,
  // this makes the environment match what they expect. Both are no-ops when
  // the thing is already there.
  async function prepareTwrpForInstall(c) {
    addLog('Preparing recovery environment…');

    // /data holds everything we are about to install AND survives the boot
    // partition write, which is the whole reason the install happens before
    // the flash. TWRP does not always mount it on its own.
    //
    // Four ways, because one `mount /data` covers only the TWRP builds whose
    // fstab already names it. `twrp mount data` drives TWRP's own mounting
    // (which knows about decryption); the by-name attempts cover a build
    // whose fstab entry is missing or names the wrong filesystem, and both
    // directory spellings exist in the field. Each is a no-op once /data is
    // up, so this costs one round trip on a device where the first worked.
    const mounted = async () =>
      !!(await c.shell('grep " /data " /proc/mounts || true')).trim();
    if (!await mounted()) {
      await c.shell('mount /data 2>&1; twrp mount data 2>&1');
    }
    if (!await mounted()) {
      await c.shell(
        'for d in /dev/block/by-name/userdata /dev/block/bootdevice/by-name/userdata; do '
        + '[ -e "$d" ] || continue; '
        + 'for t in ext4 f2fs; do mount -t $t "$d" /data 2>/dev/null && break 2; done; '
        + 'done');
    }
    // Mounted is not the same as usable — a read-only mount passes the check
    // above and fails every push afterwards. Everything here writes to /data.
    const dataOk = await mounted()
      && (await c.shell('touch /data/.em_write_test 2>&1 && rm -f /data/.em_write_test '
                        + '&& echo _WRITEOK')).includes('_WRITEOK');
    if (!dataOk) {
      // Say what was found. The old message named TWRP's Mount menu as the
      // fix, which does not help when the partition will not mount there
      // either — reported in #598 on a FireOS 6 device where /data was
      // missing from `df` under Android too.
      const ev = await c.shell(
        'echo "BYNAME=$(ls /dev/block/by-name/ 2>/dev/null | grep -i -e user -e data | tr \'\\n\' \' \')"; '
        + 'echo "FSTAB=$(grep -i /data /etc/recovery.fstab 2>/dev/null | tr \'\\n\' \'|\')"; '
        + 'echo "BLKID=$(blkid 2>/dev/null | grep -i -e userdata -e /data | tr \'\\n\' \'|\')"');
      ev.split('\n').map(l => l.trim()).filter(Boolean)
        .forEach(l => addLog(`  ${l}`, 'warn'));
      throw new Error('/data could not be mounted in TWRP, so there is nowhere '
        + 'to install EchoMuse — tried the fstab entry, TWRP\'s own mount, and '
        + 'the userdata partition directly as ext4 and f2fs. Nothing has been '
        + 'written and the device is still in TWRP.\n\n'
        + 'A userdata partition that mounts nowhere usually needs reformatting: '
        + 'TWRP\'s Wipe → Format Data, which ERASES everything on /data. If you '
        + 'would rather not, attach the three lines above to a GitHub issue.');
    }
    addLog(`  /data mounted`);

    // adbd runs as root here, so `su` is redundant — and frequently absent,
    // which would fail every shared step with "su: not found". A shim costs
    // nothing and leaves the shared functions untouched.
    const uid = (await c.shell('id -u')).trim();
    if (uid !== '0') {
      throw new Error(`Expected a root shell in TWRP, got uid ${uid || '(unknown)'}.`);
    }
    // The test is whether `su` RUNS, never whether a file called su exists.
    // A shim with an unusable interpreter is on PATH and executable, so
    // `command -v su` says yes and every `su -c` after it still dies with
    // "su: not found" — the shell's message for ENOENT on exec is the same
    // whether the binary or its interpreter is the thing missing. That made a
    // failed first attempt hand the retry a broken shim, which then SKIPPED
    // this whole block and reported the environment ready (measured on
    // G090LF3C4D5E6F7A, 2026-09-06: step 3 green, every su in step 4 dead).
    let suUid = (await c.shell('su -c "id -u" 2>&1')).trim();
    if (suUid !== '0') {
      addLog('  no working su in recovery — installing a shim (everything here is already root)');
      // There is no /bin on Android or in a TWRP ramdisk — the shell is
      // /sbin/sh here and /system/bin/sh under Android — so a `#!/bin/sh`
      // shim is unrunnable by construction. Ask the device which one it has
      // rather than naming one and hoping.
      const sh = (await c.shell(
        'for p in /sbin/sh /system/bin/sh /bin/sh; do [ -x "$p" ] && { echo "$p"; break; }; done'
      )).trim();
      if (!sh) {
        throw new Error('No usable shell found in recovery (tried /sbin/sh, '
          + '/system/bin/sh, /bin/sh), so "su" cannot be shimmed.');
      }
      const writeOut = (await c.shell(
        `printf '#!${sh}\\n[ "$1" = "-c" ] && shift\\nexec ${sh} -c "$*"\\n' > /sbin/su 2>&1; `
        + 'chmod 755 /sbin/su 2>&1'
      )).trim();
      if (writeOut) addLog(`  → ${writeOut}`);
      suUid = (await c.shell('su -c "id -u" 2>&1')).trim();
      if (suUid !== '0') {
        throw new Error(`Could not make "su" work in recovery (shell ${sh}, `
          + `got "${suUid}"). /sbin is a tmpfs and should be writable — if the `
          + 'write above reported an error, this TWRP build is not one the '
          + 'wizard can drive.');
      }
      addLog(`  su → ${sh}`);
    }

    // The shared steps stage uploads through /sdcard. In recovery that is not
    // mounted, and on Mode-3 FireOS 6 /sdcard is a symlink on RO squashfs `/`
    // pointing at /storage/self/primary (with /storage on writable tmpfs).
    // Point it at real /data storage so a 15MB push never hits RAM.
    const sdcard = (await c.shell(
      '[ -d /sdcard ] && touch /sdcard/.em_sdtest 2>/dev/null && rm -f /sdcard/.em_sdtest '
      + '&& echo yes || echo no')).trim();
    if (sdcard !== 'yes') {
      await c.shell(
        'mkdir -p /data/media/0 && (ln -sf /data/media/0 /sdcard 2>/dev/null '
        + '|| { mkdir -p /storage/self && ln -sf /data/media/0 /storage/self/primary; })');
      addLog('  /sdcard → /data/media/0');
    }
    addLog('Recovery environment ready.', 'ok');
  }

  // emOS flow: make sure the WiFi driver's NVRAM record exists.
  //
  // The kernel reads /data/nvram/APCFG/APRDEB/WIFI at WLAN init (country,
  // 5GHz enable, band-edge TX power) and falls back to the driver's built-in
  // values without it. On FireOS nvram_daemon writes it at every boot; emOS
  // never runs that daemon, so a device whose /data was wiped — the wizard's
  // option, or a factory reset — runs on the fallback, which has not been
  // measured against stock. Writing stock's record removes the question.
  //
  // Biscuit has no nvram partition, so stock's record is only ever the
  // compiled default `stWifiCfgDefault` from libcustom_nvram.so plus
  // _nvramRecord's trailer — identical on EFF and VVV and in both FireOS 5 and
  // 6's library (2026-09-19). It is read from THIS device's /system, so nothing
  // of Amazon's ships with EchoMuse.
  //
  // Never overwrites: a record that exists is the one stock wrote. A failure
  // warns and carries on — WiFi works on the fallback (the spare ran on it).
  async function ensureWifiNvram(c) {
    if (provBoard === 'crumpet' || crumpetDirectRef.current) return;
    const REC = '/data/nvram/APCFG/APRDEB/WIFI';
    const have = (await c.shell(`[ -s ${REC} ] && echo HAVE || echo NONE`)).trim();
    if (have === 'HAVE') {
      addLog('  WiFi NVRAM record present — kept.');
      return;
    }
    const warn = why => addLog(`WiFi NVRAM record not written: ${why} WiFi still works on `
      + 'the driver\'s built-in defaults.', 'warn');
    // Same partition resolution and private mount as _sysreadScript. FireOS 6
    // keeps the library under the nested system/ and in vendor/lib; FireOS 5
    // at the root in lib/.
    const out = await c.shell(
      'SLOT=$(getprop ro.boot.slot_suffix); S=""; '
      + 'for d in /dev/block/platform/*/by-name /dev/block/by-name; do '
      + '  for n in "system$SLOT" system_a system; do '
      + '    [ -z "$S" ] && [ -e "$d/$n" ] && S=$(readlink -f "$d/$n"); done; done; '
      + '[ -z "$S" ] && { echo NOSYSTEM; exit 0; }; '
      + 'M=$(mount | sed -n "s|^$S on \\([^ ]*\\) .*|\\1|p" | sed -n 1p); OWN=""; '
      + 'if [ -z "$M" ]; then M=/tmp/em_sysread; mkdir -p "$M"; OWN=1; '
      + '  mount -o ro "$S" "$M" 2>&1 || echo "MOUNTFAIL"; fi; '
      + 'L=""; for p in system/vendor/lib system/lib vendor/lib lib; do '
      + '  [ -z "$L" ] && [ -f "$M/$p/libcustom_nvram.so" ] && L="$M/$p/libcustom_nvram.so"; done; '
      + 'echo "LIB=$L"; [ -n "$L" ] && cp "$L" /tmp/em-nvram.so && echo _NVLIB_OK; '
      + '[ -n "$OWN" ] && { umount "$M" 2>/dev/null; rmdir "$M" 2>/dev/null; }; true');
    if (!out.includes('_NVLIB_OK')) {
      warn(out.includes('NOSYSTEM') ? 'no system partition found.'
         : out.includes('MOUNTFAIL') ? '/system would not mount.'
         : 'libcustom_nvram.so is not on /system.');
      return;
    }
    const data = _elfSymbol(await c.pull('/tmp/em-nvram.so'), 'stWifiCfgDefault');
    await c.shell('rm -f /tmp/em-nvram.so');
    if (!data || data.length !== 512) {
      warn(`the library\'s WiFi default is ${data ? data.length + ' bytes, not 512' : 'missing'}.`);
      return;
    }
    const rec = _nvramRecord(data);
    await c.push('/tmp/em-wifi-nvram', rec);
    // Ownership and modes as stock's init and libnvram leave them: root:system
    // (0:1000, numeric because recovery's busybox has no Android group names),
    // 2771 on the directories, 660 on the record.
    const w = (await c.shell(
      '( mkdir -p /data/nvram/APCFG/APRDEB && '
      + 'chown 0:1000 /data/nvram /data/nvram/APCFG /data/nvram/APCFG/APRDEB && '
      + 'chmod 2771 /data/nvram /data/nvram/APCFG /data/nvram/APCFG/APRDEB && '
      + `cp /tmp/em-wifi-nvram ${REC} && chown 0:1000 ${REC} && chmod 660 ${REC} && `
      + 'echo _NVW_OK ) 2>&1; rm -f /tmp/em-wifi-nvram')).trim();
    const back = w.includes('_NVW_OK') ? await c.pull(REC) : null;
    if (!back || back.length !== rec.length || back.some((b, i) => b !== rec[i])) {
      await c.shell(`rm -f ${REC}`);
      warn(`the write did not verify${w.includes('_NVW_OK') ? '' : ` (${w})`}, so it was removed.`);
      return;
    }
    addLog('  WiFi NVRAM record written from this device\'s own /system (stock default).', 'ok');
  }

  // Mode-3 FireOS 6 on crumpet ships no flash_erase, nandwrite or bcbtool.
  // Push our static ARM32 emOS init (verified for NAND/BCB helpers BEFORE
  // upload so an older init without --bcb-status can never reboot the device)
  // to /data/local/tmp/em_mtd and confirm its MD5 on-device before running.
  const EM_MTD = '/data/local/tmp/em_mtd';
  function _bytesContainAscii(buf, needle) {
    if (!buf || !needle) return false;
    const n = needle.length;
    if (buf.length < n) return false;
    const codes = new Uint8Array(n);
    for (let i = 0; i < n; i++) codes[i] = needle.charCodeAt(i);
    outer: for (let i = 0; i <= buf.length - n; i++) {
      if (buf[i] !== codes[0]) continue;
      for (let j = 1; j < n; j++) if (buf[i + j] !== codes[j]) continue outer;
      return true;
    }
    return false;
  }
  function _initHasCrumpetTools(bytes) {
    return _bytesContainAscii(bytes, '--bcb-activate')
        && _bytesContainAscii(bytes, '--bcb-success')
        && _bytesContainAscii(bytes, '--mtd-slot-info')
        && _bytesContainAscii(bytes, '--check-system');
  }
  function _parseBcbStatus(out) {
    const line = (out || '').trim();
    const active = ((line.match(/\bactive=([ab])\b/) || [])[1]) || '';
    const slotA  = ((line.match(/\bslot_a=([0-9a-f]{2})\b/i) || [])[1]) || '';
    const slotB  = ((line.match(/\bslot_b=([0-9a-f]{2})\b/i) || [])[1]) || '';
    const vcM    = line.match(/\bvalid_count=(\d+)\b/);
    const validCount = vcM ? Number(vcM[1]) : 1;
    return { line, active, slotA, slotB, validCount };
  }
  function _bcbSlotBootable(hexByte) {
    if (!/^[0-9a-f]{2}$/i.test(hexByte || '')) return false;
    const v = parseInt(hexByte, 16);
    const prio = v & 0x0f;
    const ok = (v & 0x80) !== 0;
    const tries = (v >> 4) & 0x07;
    return prio > 0 && (ok || tries > 0);
  }
  async function ensureEmMtd(c) {
    let bytes = null;
    let sourceLabel = '';
    if (initFile) {
      const localBytes = new Uint8Array(await initFile.arrayBuffer());
      if (_initHasCrumpetTools(localBytes)) {
        bytes = localBytes;
        sourceLabel = `local ${initFile.name}`;
      }
    }
    if (!bytes) {
      const resp = await fetch(ingressPath('/api/provision/emos_init?arch=arm'), {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (resp.ok) {
        const fetched = new Uint8Array(await resp.arrayBuffer());
        if (_initHasCrumpetTools(fetched)) {
          bytes = fetched;
          sourceLabel = 'controller release init32';
        } else {
          throw new Error(
            'The controller\'s 32-bit emOS init does not include the crumpet MTD/BCB '
            + 'helpers (--bcb-activate / --mtd-slot-info / --check-system). Update to a '
            + 'newer emOS release or select a local crumpet-capable init32 file. '
            + 'Nothing has been written.');
        }
      } else {
        let detail = `HTTP ${resp.status}`;
        try { const j = await resp.json(); detail = j.message || j.error || detail; } catch {}
        throw new Error(`Could not fetch 32-bit emOS init for crumpet MTD helper (${detail}).`);
      }
    }
    const wantMd5 = await _md5Hex(bytes);
    const T = await deviceTools(c);
    const curMd5 = ((await c.shell(`[ -x ${EM_MTD} ] && ${T.md5sum} ${EM_MTD} 2>/dev/null || true`)) || '')
      .trim().split(/\s+/)[0];
    if (curMd5 !== wantMd5) {
      addLog(`Uploading verified static ARM32 MTD/BCB helper (${sourceLabel})…`);
      await c.push(EM_MTD, bytes, pct => setProgress({ label: 'Uploading MTD helper', pct }));
      setProgress(null);
      await c.shell(`chmod 755 ${EM_MTD}`);
      const gotMd5 = ((await c.shell(`${T.md5sum} ${EM_MTD} 2>/dev/null`)) || '').trim().split(/\s+/)[0];
      if (gotMd5 !== wantMd5) {
        await c.shell(`rm -f ${EM_MTD}`);
        throw new Error(
          `MTD/BCB helper arrived corrupted on device (md5 ${gotMd5 || 'unreadable'}, `
          + `expected ${wantMd5}). Nothing has been written.`);
      }
    }
    const help = await c.shell(`${EM_MTD} --help 2>&1 || true`);
    if (!help.includes('--bcb-activate') || !help.includes('--mtd-slot-info')
        || !help.includes('--check-system')) {
      throw new Error(
        `Uploaded helper (${EM_MTD}) does not advertise crumpet MTD/BCB commands in --help. `
        + 'Refusing to run it. Nothing has been written.');
    }
    const out = (await c.shell(`${EM_MTD} --bcb-status 2>&1`)).trim();
    const bcb = _parseBcbStatus(out);
    if (!bcb.active) {
      throw new Error(
        `MTD/BCB helper (${EM_MTD}) could not read the Amazon rolling BCB in misc: `
        + `${out || '(no output)'}. Nothing has been written.`);
    }
    if (bcb.validCount < 1) {
      throw new Error(
        `Amazon rolling BCB in misc has no valid block (${out}); `
        + 'refusing to modify misc. Nothing has been written.');
    }
    addLog(`  MTD helper ready (${out})`, 'ok');
    return bcb;
  }

  async function _assertCrumpetSession(c, plan, expectedSerial, requireActiveNotTarget) {
    const curSerial = await _readSerial(c);
    if (!expectedSerial || !curSerial || curSerial !== expectedSerial) {
      throw new Error(
        `Connected device serial is "${curSerial || 'unknown'}", expected "${expectedSerial || 'unknown'}". `
        + 'Refusing to write to a different or unidentified Echo.');
    }
    const suf = ((await c.shell(
      's=$(getprop ro.boot.slot_suffix 2>/dev/null); '
      + '[ -z "$s" ] && s=$(sed -n "s/.*androidboot\\.slot_suffix=\\(_[ab]\\).*/\\1/p" /proc/cmdline); '
      + 'echo "$s"')) || '').trim();
    const curBooted = suf === '_b' ? 'b' : suf === '_a' ? 'a' : '';
    if (!curBooted || curBooted !== plan.booted) {
      throw new Error(
        `Crumpet booted slot is "${curBooted || 'unknown'}" (suffix "${suf}"), expected `
        + `slot ${plan.booted.toUpperCase()}. Re-run from the escrow step. Nothing has been written.`);
    }
    const bcb = await ensureEmMtd(c);
    const fallbackByte = plan.booted === 'a' ? bcb.slotA : bcb.slotB;
    if (!_bcbSlotBootable(fallbackByte)) {
      throw new Error(
        `Preserved Mode-3 fallback slot ${plan.booted.toUpperCase()} is not boot-eligible `
        + `in misc BCB (${bcb.line}). Refusing to proceed without a bootable fallback.`);
    }
    if (requireActiveNotTarget && bcb.active === plan.target) {
      throw new Error(
        `misc BCB already selects target slot ${plan.target.toUpperCase()} for the next boot `
        + `(${bcb.line}) while running from slot ${plan.booted.toUpperCase()}. Refusing to `
        + `erase ${plan.targetPart} while it is the active boot target — switch BCB back to `
        + `slot ${plan.booted.toUpperCase()} first.`);
    }
    return bcb;
  }

  // Step 2 — escrow. THE MOST IMPORTANT STEP IN THE FLOW, because it is the
  // only one that makes every step after it reversible.
  async function runEscrowBoot(c) {
    await prepareTwrpForInstall(c);

    if (provBoard === 'crumpet' || crumpetDirectRef.current) {
      const bcb = await ensureEmMtd(c);
      addLog('Checking SLC NAND boot slots (bad-block-safe) on crumpet…');
      const files = _emosSystemFiles();
      const needCrumpet = files.crumpet.join(' ');
      const slotOut = await c.shell(
        's=$(getprop ro.boot.slot_suffix 2>/dev/null); '
        + '[ -z "$s" ] && s=$(sed -n "s/.*androidboot\\.slot_suffix=\\(_[ab]\\).*/\\1/p" /proc/cmdline); '
        + 'echo "SUFFIX=$s"; '
        + `${EM_MTD} --mtd-slot-info 2>&1`);
      const suffix = ((slotOut.match(/^SUFFIX=(\S*)/m) || [])[1] || '').trim();
      const slots = classifyBootSlots(slotOut);
      const sizes = {};
      for (const m of slotOut.matchAll(/^MTD_SIZE ([ab]) (\d+)$/gm)) sizes[m[1]] = Number(m[2]);
      addLog(`  BCB: ${bcb.line}`);
      addLog(`  slot A: ${slots.a.state} (${slots.a.dev || 'none'}), slot B: ${slots.b.state} (${slots.b.dev || 'none'})`);
      const plan = chooseCrumpetBootSlots(slots, suffix, sizes);
      if (!plan.ok) throw new Error(plan.reason);
      const fallbackByte = plan.booted === 'a' ? bcb.slotA : bcb.slotB;
      if (!_bcbSlotBootable(fallbackByte)) {
        throw new Error(
          `Preserved Mode-3 slot ${plan.booted.toUpperCase()} is not boot-eligible in misc BCB `
          + `(${bcb.line}). Nothing has been written.`);
      }
      if (bcb.active === plan.target) {
        throw new Error(
          `misc BCB already selects target slot ${plan.target.toUpperCase()} for the next boot `
          + `(${bcb.line}) while booted on slot ${plan.booted.toUpperCase()}. Refusing to `
          + `install over the active boot target — restore BCB to slot ${plan.booted.toUpperCase()} first.`);
      }
      addLog(`  → ${plan.reason}`, 'ok');

      addLog(`Validating target FireOS 6 /system (system_${plan.target}) read-only…`);
      const sysProbe = await c.shell(
        `echo "ACTIVE_SLOT=${plan.booted}"; `
        + `echo "TARGET_SLOT=${plan.target}"; `
        + `${EM_MTD} --check-system ${plan.target} ${needCrumpet} 2>&1; `
        + `${EM_MTD} --check-system ${plan.booted} ${needCrumpet} 2>&1; `
        + 'echo _DONORPROBE_OK');

      addLog(`Reading ${plan.donorPart} (${plan.donorDev}) via ${EM_MTD} (bad-block-safe)…`);
      const rd = (await c.shell(`${EM_MTD} --mtd-read ${plan.donorPart} /data/local/tmp/emos_ref.img 2>&1; echo _MTDRC=$?`)).trim();
      addLog(`  ${rd.split('\n')[0] || '(done)'}`);
      if (!/_MTDRC=0/.test(rd)) {
        await c.shell('rm -f /data/local/tmp/emos_ref.img');
        throw new Error(`Could not read ${plan.donorPart} off crumpet NAND: ${rd}`);
      }
      const expectedBytes = Number(((rd.match(/\bbytes=(\d+)\b/) || [])[1]) || 0);
      const ref = await c.pull('/data/local/tmp/emos_ref.img');
      await c.shell('rm -f /data/local/tmp/emos_ref.img');
      if (!expectedBytes || ref.length !== expectedBytes) {
        throw new Error(
          `Pulled ${ref.length} bytes from ${plan.donorPart}, expected ${expectedBytes || 'valid'} bytes. `
          + 'Nothing has been written.');
      }

      const magic = new TextDecoder().decode(ref.slice(0, 8));
      if (magic !== 'ANDROID!') {
        throw new Error(
          `Read ${ref.length} bytes from ${plan.donorPart} and it does not start with "ANDROID!" `
          + `(got "${magic.replace(/[^\x20-\x7e]/g, '.')}"). Nothing has been written.`);
      }
      const donorProbe = parseDonorProbe(sysProbe);
      const heads = [{ name: plan.donorPart, arch: await _kernelArchOf(ref) }];
      const gate = donorVerdict({ probe: donorProbe, layout: 'mtd', heads, files, board: 'crumpet' });
      for (const line of gate.confirmed) addLog(`  ✓ ${line}`, 'ok');
      for (const line of gate.notes) addLog(`  ${line}`, 'warn');
      if (!gate.ok) throw new Error(gate.reason);

      const md5 = await _md5Hex(ref);
      addLog(`Escrowed ${(ref.length / 1024 / 1024).toFixed(1)} MB from ${plan.donorPart}, md5 ${md5}`, 'ok');
      const serial = await _readSerial(c);
      if (!serial) {
        throw new Error(
          'Could not read the Echo serial number during escrow. '
          + 'Refusing to proceed without a verified device identity.');
      }
      setEmosPlan({ ...plan, origBcbActive: bcb.active, origBcbSlotA: bcb.slotA, origBcbSlotB: bcb.slotB, serial });
      setEmosTarget(plan.targetDev);
      setEmosRef({ bytes: ref, md5, target: plan.donorDev, partSize: plan.targetSize, serial });
      await _recordEscrow(serial, md5, ref.length, 'stock');
      _downloadBytes(ref, escrowFileName('echomuse-stock-boot', serial, md5));
      addLog('A copy has been downloaded to your computer. KEEP IT — Mode-3 FireOS also remains '
           + `untouched in slot ${plan.booted.toUpperCase()} as a fallback.`, 'warn');
      return;
    }

    addLog('Checking which partition the boot image lives in…');
    const probe = await c.shell(
      'd=$(readlink -f /dev/block/other-boot 2>/dev/null); echo "TARGET=$d"; '
      + 'if [ -b "$d" ]; then echo "ISBLK=yes"; else echo "ISBLK=no"; fi; '
      // The slot the BOOTLOADER picked. ro.boot.* comes from the kernel
      // cmdline LK passed, so it is true inside TWRP too — unlike the
      // ro.build.* properties, which describe the recovery ramdisk. Empty on
      // amonet v1, where other-boot answers the same question.
      + 's=$(getprop ro.boot.slot_suffix 2>/dev/null); echo "SUFFIX=$s"; '
      + 'sd=$(readlink -f /dev/block/by-name/boot$s 2>/dev/null); echo "SLOTDEV=$sd"; '
      + 'if [ -b "$sd" ]; then echo "SLOTBLK=yes"; else echo "SLOTBLK=no"; fi; '
      // Glob every boot_* rather than naming the four we expect: the payload
      // is only visible under TWRP as boot_a_amonet/boot_b_amonet, and a
      // fixed list cannot report a name it was not told to look for. Both
      // by-name directories, because amonet v2's TWRP has only the short one.
      + 'for n in /dev/block/platform/*/by-name/boot_* /dev/block/by-name/boot_*; do '
      + '[ -e "$n" ] && echo "NAME ${n##*/} $(readlink -f "$n" 2>/dev/null)"; done; '
      // What each boot slot HOLDS, from its own 512-byte header — see
      // classifyBootSlots. `ANDROID!` says there is a boot image there at all;
      // the cmdline says whose it is. Reading the header on the device rather
      // than pulling 16MB twice.
      //
      // TWO markers, and the second one is why. `emos.system=` is stamped by
      // the packer, but only since this change — every emOS image built before
      // it carries no stamp at all, and matching on that alone classified a
      // FIELDED emOS image as stock. Measured on the spare 2026-09-14: slot B
      // held an older emOS build and read as `stock`, which would have made
      // the wizard escrow an emOS image AS the stock recovery image and then
      // preserve it, while the real stock image was never found.
      //
      // `ramoops.mem_address=0x44400000` covers those: our packer has appended
      // it to every image it has ever built. The full ADDRESS rather than the
      // bare key, because it names the region the vendor device tree reserves
      // for us — the two ways of being wrong here are not equal, and reading a
      // stock image as ours is the one that overwrites it.
      + 'for x in a b; do '
      + 'd=$(readlink -f /dev/block/by-name/boot_$x 2>/dev/null); '
      + 'if [ ! -b "$d" ]; then echo "SLOT $x absent"; continue; fi; '
      + 'm=$(dd if="$d" bs=8 count=1 2>/dev/null); '
      + 'if [ "$m" != "ANDROID!" ]; then echo "SLOT $x empty $d"; continue; fi; '
      + 'c=$(dd if="$d" bs=1 skip=64 count=512 2>/dev/null | tr -d "\\000"); '
      + 'case "$c" in '
      + '*emos.system=*|*ramoops.mem_address=0x44400000*) echo "SLOT $x ours $d";; '
      + '*) echo "SLOT $x stock $d";; esac; done; '
      // The system partitions, resolved by NAME here because this is the one
      // place those names exist — emOS has no by-name map of its own.
      + 'for x in a b; do '
      + 'sd=$(readlink -f /dev/block/by-name/system_$x 2>/dev/null); '
      + '[ -b "$sd" ] && echo "SYS $x $sd"; done');
    // The same guard the FireOS flow uses, and for the same reason: the
    // by-name map is INVERTED between TWRP and Android, and reading the wrong
    // alias here would escrow the amonet unlock payload while calling it a
    // boot image — then flash emOS over the unlock at step 6.
    const boot = classifyBootTarget(probe);
    if (!boot.ok) throw new Error(boot.reason);
    addLog(`  → ${boot.reason}`, boot.warn ? 'warn' : 'ok');

    // WHICH SLOT KEEPS STOCK, AND WHICH ONE emOS GOES IN.
    //
    // Not the slot the device booted, which is what this used to write: on a
    // stock device that IS the stock slot, so every provision destroyed the
    // only stock boot image on the device — the build reference for any future
    // emOS image, and the only way back to FireOS. Both are things we ship
    // neither of.
    //
    // v1 is left alone. Its `other-boot` alias already names the slot that is
    // not running, which is the same answer this arrives at, and it has no BCB
    // to point afterwards.
    let plan = null, slots = null;
    if (boot.layout === 'v2') {
      slots = classifyBootSlots(probe);
      addLog(`  slot A: ${slots.a.state}, slot B: ${slots.b.state}`);
      plan = chooseBootSlots(slots, (probe.match(/SUFFIX=(\S*)/) || [])[1] || '');
      if (!plan.ok) throw new Error(plan.reason);
      addLog(`  → ${plan.reason}`, 'ok');
    }

    // THE UNLOCK, THE RECOVERY, BOTH SYSTEMS AND EVERY STOCK KERNEL MUST AGREE
    // before anything is read for the build (#619) — see donorVerdict. Every
    // stock image is checked, not only the donor: on v2 the one left in B is
    // the way back, and a way back that cannot boot is not one.
    addLog('Checking this Echo is in a state emOS can be built from…');
    const files = _emosSystemFiles();
    const donorProbe = parseDonorProbe(await c.shell(_donorProbeScript(files)));
    // lk_a's first eight bytes, read here rather than with `od` on the device.
    if (donorProbe.lkDev) {
      await c.shell(`dd if=${donorProbe.lkDev} of=/tmp/em_lk.bin bs=8 count=1 2>/dev/null`);
      const e = await c.pull('/tmp/em_lk.bin');
      await c.shell('rm -f /tmp/em_lk.bin');
      if (e && e.length >= 8) {
        donorProbe.lk = [...e.subarray(0, 8)].map(b => b.toString(16).padStart(2, '0')).join('');
      }
    }
    addLog(`  lk_a (${donorProbe.lkDev || 'not found'}): ${donorProbe.lk || 'unreadable'}`);
    const toCheck = plan
      ? ['a', 'b'].filter(x => slots[x].state === 'stock')
                  .map(x => ({ name: `boot_${x}`, dev: slots[x].dev }))
      : [{ name: 'the boot image', dev: boot.target }];
    const heads = [];
    for (const t of toCheck) {
      await c.shell(`dd if=${t.dev} of=/tmp/em_head.img bs=65536 count=1 2>/dev/null`);
      const head = await c.pull('/tmp/em_head.img');
      await c.shell('rm -f /tmp/em_head.img');
      heads.push({ name: t.name, arch: await _kernelArchOf(head) });
    }
    const gate = donorVerdict({ probe: donorProbe, layout: boot.layout, heads, files,
                                board: provBoard });
    for (const line of gate.confirmed) addLog(`  ✓ ${line}`, 'ok');
    for (const line of gate.notes) addLog(`  ${line}`, 'warn');
    if (!gate.ok) throw new Error(gate.reason);
    setEmosPlan(plan);
    // The ESCROW and the build reference come from the donor; the flash goes to
    // the target. They are deliberately different partitions now.
    setEmosTarget(plan ? plan.targetDev : boot.target);

    // IS THIS DEVICE ACTUALLY UNLOCKED? Checked here rather than at step 0,
    // because this is where the evidence is: amonet's unlock reshapes the
    // by-name map, and `boot_a_amonet` / `boot_b_amonet` exist only on a
    // device it has been applied to. Android's map does not show them at all,
    // so the question cannot be answered from where step 0 stands.
    //
    // Reaching TWRP is itself strong evidence — you get here by running
    // amonet — so this is belt and braces rather than the only guard. It
    // costs nothing, and the failure it prevents is a device that takes the
    // flash and then does not boot, which is the most expensive outcome
    // available here.
    //
    // v2 keeps its payload in expdb rather than in a partition alias, so the
    // absence of boot_*_amonet there is expected and says nothing. Step 1 has
    // already identified the unlock generation from lk_a and the TWRP
    // version; warning again here would contradict it.
    const amonet = /NAME boot_[ab]_amonet /.test(probe);
    if (boot.layout === 'v2') {
      addLog(`  amonet v2 layout, booted slot `
           + `${boot.slot.slice(1).toUpperCase()}`, 'ok');
    } else if (!amonet) {
      addLog('No amonet partitions in the by-name map — this device may be '
           + 'unlocked by some other means. If the flash does not boot, start '
           + 'there.', 'warn');
    } else {
      addLog('  amonet unlock confirmed in the partition map', 'ok');
    }

    // The escrow is the STOCK image — the build input and the undo. On v2 that
    // is the donor slot, which is not necessarily the one LK reports booting.
    const refDev = plan ? plan.donorDev : boot.target;
    addLog(`Reading ${refDev} off the device (10–20s)…`);
    const ddOut = await c.shell(`dd if=${refDev} of=/tmp/emos_ref.img bs=1048576 2>&1`);
    addLog(ddOut.trim() || '(done)');
    const ref = await c.pull('/tmp/emos_ref.img');
    await c.shell('rm -f /tmp/emos_ref.img');

    const magic = new TextDecoder().decode(ref.slice(0, 8));
    if (magic !== 'ANDROID!') {
      throw new Error(
        `Read ${ref.length} bytes from ${refDev} and it does not start with `
        + `"ANDROID!" (got "${magic.replace(/[^\x20-\x7e]/g, '.')}"). That is not a boot `
        + `image, so nothing is being escrowed or flashed.`);
    }
    const md5 = await _md5Hex(ref);
    addLog(`Escrowed ${(ref.length / 1024 / 1024).toFixed(1)} MB, md5 ${md5}`, 'ok');
    const serial = await _readSerial(c);
    setEmosRef({ bytes: ref, md5, target: refDev, serial });
    await _recordEscrow(serial, md5, ref.length, 'stock');

    // Handed to the operator as a file as well as held in the page. The copy
    // in the browser is the convenient one; the one on their disk is the one
    // that survives this tab being closed, and it is the ten-second undo for
    // everything after this point.
    _downloadBytes(ref, escrowFileName('echomuse-stock-boot', serial, md5));
    addLog('A copy has been downloaded to your computer. KEEP IT — it is both '
         + 'the build input and the recovery image. Restoring it takes about '
         + 'ten seconds and leaves /data untouched.', 'warn');
  }

  // How much of a whole-partition read is actually the boot image. The rest is
  // padding the builder never looks at, and sending it is what put the wizard's
  // build POST over Home Assistant's ingress body limit — a 413 that never
  // reached the add-on at all (measured 2026-09-06).
  //
  // Four little-endian u32s at fixed offsets, verified against real headers off
  // G090LF2B3C4D5E6F and G090LF3C4D5E6F7A. This is NOT a second copy of
  // split_reference(): that goes on to parse the MTK wrapper and split the DTBs,
  // and everything it reads lives inside the region computed here. It also
  // validates what it is given, so a wrong answer here fails loudly on the next
  // call rather than producing a bad image.
  //
  // Returns 0 when the header does not parse or the arithmetic lands outside the
  // buffer, meaning "send the whole thing" — a size optimisation must never be
  // the reason a build cannot happen.
  // fetch() with a deadline covering the whole exchange, body included. Rejects
  // with name 'TimeoutError' when it passes.
  async function fetchWithDeadline(url, options, ms) {
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), ms);
    try {
      const resp = await fetch(url, { ...options, signal: ctl.signal });
      const body = await resp.arrayBuffer();
      return new Response(body, { status: resp.status, statusText: resp.statusText,
                                  headers: resp.headers });
    } catch (e) {
      if (ctl.signal.aborted) {
        const err = new Error(`no answer within ${Math.round(ms / 1000)}s`);
        err.name = 'TimeoutError';
        throw err;
      }
      throw e;
    } finally {
      clearTimeout(timer);
    }
  }

  // Sends `bytes` to /api/provision/upload_chunk in pieces under nginx's 1MB
  // default body limit and returns the upload's id for the build POST (#800).
  // A proxy in front of Home Assistant refused the image in one request
  // (#769, #1001), with a 413 the controller never saw. `post(query, piece)`
  // makes the request; a piece that fails on the network is retried, which
  // the controller accepts because the bytes match what it already holds.
  async function _sendInChunks(bytes, post) {
    const CHUNK = 512 * 1024;
    const id = Array.from(crypto.getRandomValues(new Uint8Array(16)),
      b => b.toString(16).padStart(2, '0')).join('');
    for (let offset = 0; offset < bytes.length; offset += CHUNK) {
      const piece = bytes.subarray(offset, offset + CHUNK);
      const query = `?id=${id}&offset=${offset}&total=${bytes.length}`;
      let resp;
      for (let attempt = 1; ; attempt++) {
        try { resp = await post(query, piece); break; } catch (e) {
          if (attempt >= 3) throw e;
        }
      }
      if (resp.status === 413) {
        throw new Error('Something in front of Home Assistant refused a 512 KB '
          + 'request (HTTP 413). That is a reverse proxy\'s upload limit '
          + '(nginx: client_max_body_size); raise it to 2m or more and retry. '
          + 'Nothing has been written to the Echo.');
      }
      if (!resp.ok) {
        let detail = `HTTP ${resp.status}`;
        try { const j = await resp.json(); detail = j.message || j.error || detail; } catch {}
        throw new Error(`The controller refused part of the image: ${detail}`);
      }
    }
    return id;
  }

  function _bootImageLength(bytes) {
    if (!bytes || bytes.length < 2048) return 0;
    if (new TextDecoder().decode(bytes.slice(0, 8)) !== 'ANDROID!') return 0;
    const hdr  = new DataView(bytes.buffer, bytes.byteOffset);
    const page = hdr.getUint32(36, true);
    if (!page || page > bytes.length) return 0;
    const upTo = n => Math.ceil(n / page) * page;
    const end = page + upTo(hdr.getUint32(8, true))
                     + upTo(hdr.getUint32(16, true))
                     + upTo(hdr.getUint32(24, true));
    return (end > page && end <= bytes.length) ? end : 0;
  }

  // Step 5 — build. The controller does the packing; see em_emos_build.py for
  // why it is there and not here.

  // The build POST had no deadline, so a request that never came back (#689)
  // left the step spinning with nothing to say where it stopped. The
  // controller's own worst case is ~130s (release lookup 10s, payload download
  // 120s), plus the 9MB upload on a slow link.
  const EMOS_BUILD_DEADLINE_MS = 5 * 60 * 1000;
  async function runBuildEmos(useLatest) {
    if (!emosRef) {
      throw new Error('No escrowed boot image — run the Escrow Boot Image step first.');
    }

    // The init comes from the latest emOS release by default, and the CONTROLLER
    // resolves it rather than the wizard fetching it first.
    //
    // That is not a tidying-up. The init must match the escrowed image's KERNEL
    // architecture — FireOS 5 boots a 64-bit kernel and FireOS 6 a 32-bit one,
    // and an init of the wrong one takes the flash and then produces no output
    // at all — and the only thing that knows which is the image itself. Choosing
    // here would mean a second copy of the sniffer in JavaScript, against the
    // one in em_emos_build.py, and the two could disagree with no test able to
    // see it. The image is going to the controller anyway, so the question is
    // answered where the evidence is.
    //
    // It also keeps ~3.5MB out of a request that has already been too big once:
    // HA's ingress caps the body well below what the controller accepts, and the
    // reference plus an init was refused with a 413 that never reached the
    // add-on at all (2026-09-06).
    // useLatest OVERRIDES a chosen file, as it did before: it is a separate
    // button, so clicking it after picking a file means the operator changed
    // their mind. The old code overrode by overwriting initBlob with what it
    // fetched; nothing is fetched now, so the override has to be explicit.
    let initBlob = useLatest ? null : initFile;
    // Only sent for a hand-picked init, where nothing else knows what it is. On
    // the latest-release path the controller stamps the release's own tag, which
    // is the version the image actually is — sending a placeholder here would
    // override it and put "0.1" in /etc/os-release on every provisioned device.
    let version = useLatest ? '' : '0.1';
    if (useLatest) {
      addLog('The controller will pick the init matching this image’s kernel.');
    }
    if (!useLatest && !initBlob) {
      throw new Error('Choose an emOS init binary to build with, or use the '
        + 'latest release. Build one from emos/ with build.sh if you need a '
        + 'specific version.');
    }
    // Send the BOOT IMAGE, not the whole partition. The escrow is a
    // whole-partition read, so most of its 16MB is padding past the last
    // region — and Home Assistant's ingress proxy caps a request body well
    // below what the controller itself accepts (58MB), so the full reference
    // plus the init was refused with a 413 that never reached the add-on at
    // all: measured 2026-09-06, the emos_init GETs are in the controller log
    // and the emos_image POST simply is not.
    //
    // The end of the image is four header fields, all little-endian u32 at
    // fixed offsets — this is not a second copy of split_reference(), which
    // goes on to parse the MTK wrapper and split the DTBs. Everything that
    // function reads lives inside the region computed here, and it validates
    // what it gets, so a wrong answer fails loudly on the next line rather
    // than producing a bad image.
    const imageEnd = _bootImageLength(emosRef.bytes);
    const reference = imageEnd ? emosRef.bytes.subarray(0, imageEnd) : emosRef.bytes;
    if (reference.length < emosRef.bytes.length) {
      addLog(`  boot image is ${(reference.length/1024/1024).toFixed(1)} MB of the `
           + `${(emosRef.bytes.length/1024/1024).toFixed(1)} MB partition — sending that`);
    }
    addLog(`Sending the escrowed image (${(reference.length/1024/1024).toFixed(1)} MB) `
         + `to the controller…`);

    const post = (query, piece) => fetchWithDeadline(
      ingressPath('/api/provision/upload_chunk' + query), {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}`,
                   'Content-Type': 'application/octet-stream' },
        body: piece,
      }, 60000);
    const fd = new FormData();
    fd.append('reference_upload', await _sendInChunks(reference, post));
    // The controller checks this before it reads a byte of the image. It is
    // the integrity check on the escrow — the packer's round trip used to
    // provide one as a side effect of reproducing the boot header's SHA1, and
    // that had to be relaxed for images carrying a stale id.
    fd.append('reference_md5', await _md5Hex(reference));
    // One or the other, never both: the controller resolves the init from the
    // reference's own kernel when asked, and an explicit part wins when the
    // operator picked a file by hand.
    if (initBlob) {
      fd.append('init_upload', await _sendInChunks(
        new Uint8Array(await initBlob.arrayBuffer()), post));
    } else {
      fd.append('use_latest_init', '1');
    }
    if (version) {
      fd.append('version', version);
    }
    // Which FireOS userspace this image is built beside, stamped onto its
    // cmdline so emOS mounts that one. Resolved at the escrow step, where
    // TWRP's by-name map makes system_a/system_b readable — emOS has no such
    // map of its own, which is why it is carried in the image rather than
    // looked up at boot. Absent on the v1 path, where the image falls back to
    // the partition emOS hardcoded before this existed.
    if (emosPlan && emosPlan.ok && emosPlan.systemPart) {
      fd.append('system_part', String(emosPlan.systemPart));
    }
    // The board the detect step read off the device: radar's kernel has to be
    // told not to skip the ramdisk (em_emos_build.keep_initramfs).
    if (provBoard) fd.append('board', provBoard);
    const started = Date.now();
    const ticker = setInterval(() => {
      addLog(`  still waiting for the controller (${Math.round((Date.now() - started) / 1000)}s)…`);
    }, 30000);
    let resp;
    try {
      resp = await fetchWithDeadline(ingressPath('/api/provision/emos_image'), {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}` },
        body: fd,
      }, EMOS_BUILD_DEADLINE_MS);
    } catch (e) {
      if (e.name === 'TimeoutError') {
        throw new Error('The controller did not answer within 5 minutes. Nothing has '
          + 'been written to the Echo. Its log shows whether the image arrived: look '
          + 'for "emOS image" or "Fetching binary".');
      }
      throw e;
    } finally {
      clearInterval(ticker);
    }
    if (!resp.ok) {
      // The build refuses rather than warns, and every refusal names something
      // the operator can act on — surface it rather than the status code.
      let detail = `HTTP ${resp.status}`;
      try { const j = await resp.json(); detail = j.message || j.error || detail; } catch {}
      throw new Error(`The controller refused to build the image: ${detail}`);
    }
    const buf = new Uint8Array(await resp.arrayBuffer());
    const claimed = resp.headers.get('X-Image-MD5');
    const got = await _md5Hex(buf);
    if (claimed && claimed !== got) {
      throw new Error(`The built image arrived corrupted (md5 ${got}, controller said ${claimed}).`);
    }
    let info = null;
    try { info = JSON.parse(resp.headers.get('X-Build-Info') || 'null'); } catch {}
    if (info) {
      addLog(`  kernel and device trees carried over from your image `
           + `(${(info.zimage_size/1024/1024).toFixed(1)} MB + ${info.dtb_size} bytes)`);
      if (info.kernel_patched) {
        addLog('  kernel told not to skip the ramdisk (keep_initramfs), as this board\'s bootloader asks it to');
      }
      addLog(`  ramdisk ${(info.ramdisk_size/1024).toFixed(0)} KB`);
      addLog(`  cmdline ${info.cmdline}`);
    }
    addLog(`Built ${(buf.length/1024/1024).toFixed(1)} MB, md5 ${got}`, 'ok');
    setEmosImage({ bytes: buf, md5: got });
  }

  // Step 6 — flash and verify.
  // dd's stderr, which is logged and was never read. "16+0 records in / 16+0
  // records out" is the whole diagnosis of a short write, and a short write and
  // a corrupt one want opposite responses — one means the image does not fit or
  // the partition ended early, the other means retry.
  function _ddShortWrite(out) {
    const rec = [...out.matchAll(/^(\d+)\+(\d+) records (in|out)$/gm)];
    const inn = rec.find(m => m[3] === 'in');
    const got = rec.find(m => m[3] === 'out');
    if (!inn || !got) return null;
    if (inn[1] === got[1] && inn[2] === got[2]) return null;
    return `${got[1]}+${got[2]} of ${inn[1]}+${inn[2]} blocks reached the partition`;
  }

  // ── The boot slot, which is NOT chosen by writing to it ──────────────────
  //
  // Amazon's bootloader picks its slot from the BCB — a bootloader_control
  // struct in `misc` — and nothing about writing a partition changes it. So a
  // flash can be complete, verified byte for byte against the partition, and
  // still boot the OTHER slot, which reads as the flash having done nothing.
  //
  // `ro.boot.slot_suffix` cannot answer this. It is the slot the device BOOTED
  // FROM, and a v2 device switches slots on every install, so a staged switch
  // makes booted-from and boot-next different values — which is exactly the
  // state a user arrives in after installing a FireOS zip.
  //
  // Layout, read off a live device 2026-09-14 and confirmed against
  // `bcbtool dump` on the same boot. It sits at `misc` + 864, which is where
  // AOSP's bootloader_message puts `slot_suffix`; Amazon uses that space for
  // their own struct instead, so this is NOT the AOSP layout despite the
  // offset:
  //
  //   864..867  magic 0x42424100 (LE)
  //   868       version (1)
  //   869       slot A metadata
  //   870       slot B metadata
  //
  // and each metadata byte packs AOSP's bitfield — priority in the low 4 bits,
  // tries_remaining in the next 3, successful in the top one. A healthy device
  // reads A=0x8f (prio 15, tries 0, successful) and B=0x00.
  const BCB_OFFSET = 864;
  const BCB_MAGIC = '00 41 42 42';

  // Read the active slot WITHOUT bcbtool, so a device whose recovery lacks it
  // can still be told it is about to boot the wrong image. Read-only: this
  // never writes the BCB, because a malformed one is a brick and the tool that
  // ships with the recovery is the one that has been tested against this
  // bootloader.
  async function _readBcbActive(c, T) {
    const out = await c.shell(
      `${T.dd} if=/dev/block/by-name/misc bs=1 skip=${BCB_OFFSET} count=8 `
      + `2>/dev/null | od -An -tx1; echo "_BCBRAW=$?"`);
    if (!/_BCBRAW=0/.test(out)) return null;
    const hex = (out.match(/^[\s0-9a-f]+$/gm) || []).join(' ').trim().split(/\s+/);
    if (hex.length < 7) return null;
    if (hex.slice(0, 4).join(' ') !== BCB_MAGIC) return null;
    const prio = (b) => parseInt(b, 16) & 0x0f;
    return prio(hex[5]) >= prio(hex[6]) ? 'a' : 'b';
  }

  // Ask bcbtool, falling back to the raw read. A sentinel rather than
  // `command -v`: the question is whether it RUNS, and a recovery that has the
  // name on PATH but cannot execute it must not read as a working tool.
  async function _activeSlot(c, T) {
    const out = await c.shell('bcbtool get_active 2>&1; echo "_BCBRC=$?"');
    const m = /_BCBRC=0/.test(out) && out.match(/^\s*([ab])\s*$/m);
    if (m) return { slot: m[1], viaTool: true };
    const raw = await _readBcbActive(c, T);
    return raw ? { slot: raw, viaTool: false } : null;
  }

  // Point the bootloader at the slot we just wrote.
  //
  // Takes the PLAN rather than the escrow step's classification, because after
  // the stock-preservation rule those name different slots: stock keeps the
  // one it is in, emOS goes in the other, and this is what makes the device
  // boot the one we wrote.
  //
  // Returns null when the device will boot it, or a message when it will not.
  // A null plan is the v1 path, skipped entirely: `other-boot` resolves its
  // slot for free and there is no BCB of this shape to correct.
  async function _activateBootSlot(c, plan) {
    if (!plan || !plan.ok) return null;
    const want = plan.target;
    if (!/^[ab]$/.test(want || '')) {
      return `Cannot tell which slot the image was written to (target reads `
           + `"${want || 'empty'}"), so the bootloader has not been pointed at it.`;
    }
    const T = await deviceTools(c);

    if (plan.mtd) {
      await _assertCrumpetSession(c, plan, emosRef?.serial || plan.serial, false);
      const set = await c.shell(`${EM_MTD} --bcb-activate ${want} 2>&1; echo "_BCBRC=$?"`);
      const st = await c.shell(`${EM_MTD} --bcb-status 2>&1`);
      const parsed = _parseBcbStatus(st);
      if (/_BCBRC=0/.test(set) && parsed.active === want && parsed.validCount === 1) {
        await c.shell(`rm -f ${EM_MTD}`);
        addLog(`Amazon rolling BCB switched to slot ${want.toUpperCase()} (${parsed.line}).`, 'ok');
        return null;
      }
      return `emOS was written to ${plan.targetPart} and verified, but switching the Amazon rolling `
           + `BCB in misc to slot ${want.toUpperCase()} failed: ${JSON.stringify(set.trim())}`;
    }

    const before = await _activeSlot(c, T);
    if (before && before.slot !== want) {
      // The staged-switch case, and the whole reason this step exists. Say so
      // rather than silently correcting it: it means the device was mid-way
      // through a FireOS install, which the operator may want to know.
      addLog(`This device was staged to boot slot ${before.slot.toUpperCase()}, but emOS `
           + `was written to slot ${want.toUpperCase()}.`, 'warn');
    }

    const set = await c.shell(`bcbtool set_active ${want} 2>&1; echo "_BCBRC=$?"`);
    const after = await _activeSlot(c, T);

    if (after && after.slot === want) {
      addLog(`Boot slot set to ${want.toUpperCase()}${after.viaTool ? '' : ' (read from misc)'}.`, 'ok');
      return null;
    }
    // Already right and we merely could not change it: harmless, because the
    // bootloader is going to pick the slot we wrote either way.
    if (before && before.slot === want) {
      addLog('Could not set the boot slot, but it already points at the slot emOS '
           + `was written to. Continuing. (${(set.trim() || '(no output)').split('\n')[0]})`, 'warn');
      return null;
    }
    return `emOS was written to slot ${want.toUpperCase()} and verified, but the bootloader `
         + `still points at ${after ? `slot ${after.slot.toUpperCase()}` : 'an unknown slot'}. `
         + `Rebooting now would start the image that was there before, which looks exactly `
         + `like the flash having done nothing. bcbtool answered: `
         + `${JSON.stringify(set.trim()) || '(nothing)'}`;
  }

  // One write to the boot partition, verified against the partition itself.
  // Shared by the flash and the restore rather than copied: this is the only
  // code in the wizard that can leave a device unbootable, and a second copy
  // is one that drifts from the checks this one carries.
  //
  // Returns null on success, or a string naming what went wrong — the caller
  // decides whether that is a retry, a restore, or a stop.
  async function _writeBootPartition(c, target, bytes, md5, what) {
    // Before the upload, not after it: a recovery that cannot verify what it
    // is about to write should say so rather than spend a minute pushing an
    // image first. deviceTools caches per connection, so this is free on
    // every call after the first.
    const T = await deviceTools(c);

    if (emosPlan?.mtd || target.startsWith('/dev/mtd')) {
      const partName = emosPlan?.targetPart;
      if (!partName || !/^boot_[ab]$/.test(partName)) {
        return `Missing validated MTD target partition name for ${target}; re-run the escrow step.`;
      }
      await ensureEmMtd(c);
      const stage = '/data/local/tmp/emos_boot.img';
      const vfile = '/data/local/tmp/emos_verify.img';
      addLog(`Uploading the ${what} to the device…`);
      await c.push(stage, bytes, pct => setProgress({ label: `Uploading ${what}`, pct }));
      setProgress(null);
      const staged = (await c.shell(`${T.md5sum} ${stage} 2>/dev/null`)).trim().split(/\s+/)[0];
      if (staged !== md5) {
        await c.shell(`rm -f ${stage}`);
        return `The ${what} arrived on the device corrupted (md5 ${staged || 'unreadable'}, `
             + `expected ${md5}). Nothing has been written.`;
      }
      addLog('  staged and verified on the device');
      addLog(`Erasing, writing and verifying ${partName} (${target}) on SLC NAND…`);
      const t0 = Date.now();
      const wrote = (await c.shell(
        `${EM_MTD} --mtd-write ${partName} ${stage} 2>&1; rc=$?; ${T.sync}; echo _MTDRC=$rc`)).trim();
      const secs = (Date.now() - t0) / 1000;
      addLog(`  ${wrote.split('\n')[0] || '(done)'} (${secs.toFixed(1)}s)`);
      if (!/_MTDRC=0\b/.test(wrote) || !/^OK dev=/m.test(wrote)) {
        await c.shell(`rm -f ${stage}`);
        return `NAND write to ${partName} failed: ${wrote}`;
      }
      addLog('Reading back from SLC NAND to confirm full-image MD5…');
      const rb = await c.shell(
        `${EM_MTD} --mtd-read ${partName} ${vfile} ${bytes.length} >/dev/null 2>&1; rc=$?; `
        + `[ "$rc" = 0 ] && ${T.md5sum} ${vfile} 2>/dev/null; rm -f ${stage} ${vfile}; echo _RBRC=$rc`);
      const back = (rb.match(/^[0-9a-f]{32}\b/m) || [])[0] || '';
      if (!/_RBRC=0\b/.test(rb) || back !== md5) {
        return `The NAND read-back did not match (got ${back || 'unreadable'}, expected ${md5}).`;
      }
      addLog(`Write verified against ${partName} (${target}) on SLC NAND.`, 'ok');
      return null;
    }

    addLog(`Uploading the ${what} to the device…`);
    await c.push('/tmp/emos_boot.img', bytes,
      pct => setProgress({ label: `Uploading ${what}`, pct }));
    setProgress(null);

    const staged = (await c.shell(`${T.md5sum} /tmp/emos_boot.img 2>/dev/null`)).trim().split(/\s+/)[0];
    if (staged !== md5) {
      await c.shell('rm -f /tmp/emos_boot.img');
      return `The ${what} arrived on the device corrupted (md5 ${staged || 'unreadable'}, `
           + `expected ${md5}). Nothing has been written.`;
    }
    addLog('  staged and verified on the device');

    // conv=fsync where dd supports it, then sync, then drop the page cache
    // BEFORE reading back. A read-back that comes from the cache confirms the
    // cache, not the partition — and a write that reports implausible
    // throughput (this eMMC does 2.5–9 MB/s) went to cache and is lost on the
    // next boot.
    addLog(`Writing to ${target}…`);
    const t0 = Date.now();
    const wrote = await c.shell(
      `${T.dd} if=/tmp/emos_boot.img of=${target} bs=1048576${T.ddConv} 2>&1; ${T.sync}`);
    const secs = (Date.now() - t0) / 1000;
    addLog(wrote.trim() || '(done)');
    const mbps = (bytes.length / 1024 / 1024) / Math.max(secs, 0.001);
    addLog(`  ${mbps.toFixed(1)} MB/s over ${secs.toFixed(1)}s`);
    if (mbps > 60) {
      addLog('Faster than this eMMC can write, so that went to cache — the '
           + 'read-back below is the real check.', 'warn');
    }
    // dd ALWAYS prints its record counts to stderr, which is captured above.
    // Their absence means it never copied anything — it rejected its own
    // arguments and exited. That is not a failed write, it is no write, and
    // saying so is the difference between one line and an evening: a stock
    // FireOS 6 recovery's toybox dd has conv= compiled out and answers
    // "dd: conv option disabled", which otherwise presents as an impossible
    // 180MB/s followed by a read-back that still holds the old image.
    if (!/records in/i.test(wrote)) {
      await c.shell('rm -f /tmp/emos_boot.img');
      return `dd did not run: it answered ${JSON.stringify(wrote.trim()) || '(nothing)'} `
           + `and copied nothing, so ${target} is untouched and the device is `
           + `exactly as it was. This is a fault in the wizard rather than in `
           + `your device — please report it with that message.`;
    }
    const short = _ddShortWrite(wrote);
    if (short) {
      addLog(`  dd reports a short write: ${short}`, 'error');
    }
    if (/no space left/i.test(wrote)) {
      addLog('  the partition filled before the image ended — the image is '
           + 'larger than the partition it is being written to', 'error');
    }

    // Read back EXACTLY as many bytes as were written, and compare against the
    // image's own md5.
    //
    // This used to read whole megabytes and hash the image zero-padded to the
    // same length, on the reasoning that dd reads in block units. The padding
    // is the bug: dd wrote 6,914,048 bytes and the read covered 7,340,032, so
    // 425,984 bytes of the PREVIOUS boot image were being compared against
    // zeros that were never written. Every flash failed and the write was
    // always fine — measured 2026-09-06, `6+1 records out` with a full byte
    // count, two writes and four reads all agreeing on the same wrong hash.
    //
    // It hid because the only path that had ever run was the restore, whose
    // image is the whole 16MB partition — exactly sixteen blocks, so the
    // padding was empty and the comparison happened to be right.
    //
    // pack() page-aligns every region, so the length is always a multiple of
    // 2048 and the read is exact. A length that is not gets the old
    // whole-megabyte comparison, which is wrong in the same way but no worse
    // than it was, and cannot arise from an image this wizard built.
    const exact = bytes.length % 2048 === 0;
    const want = exact ? md5 : await (async () => {
      const padded = new Uint8Array(Math.ceil(bytes.length / 1048576) * 1048576);
      padded.set(bytes);
      return _md5Hex(padded);
    })();
    const readCmd = exact
      ? `${T.dd} if=${target} bs=2048 count=${bytes.length / 2048}`
      : `${T.dd} if=${target} bs=1048576 count=${Math.ceil(bytes.length / 1048576)}`;
    const readBack = async () => {
      // sync FIRST, then drop. drop_caches evicts only CLEAN pages, so a
      // dirty one survives it and the read below could still be answered from
      // cache — which would confirm the cache rather than the partition. The
      // other order happened to work, but only because the write command ends
      // in a sync of its own; this makes the read-back stand on its own.
      await c.shell(`${T.sync}; echo 3 > /proc/sys/vm/drop_caches 2>/dev/null`);
      return (await c.shell(`${readCmd} 2>/dev/null | ${T.md5sum}`))
        .trim().split(/\s+/)[0];
    };
    addLog('Reading it back…');
    const back = await readBack();
    if (back === want) {
      await c.shell('rm -f /tmp/emos_boot.img');
      addLog('Write verified against the partition itself.', 'ok');
      return null;
    }

    // A second read separates a partition that genuinely holds the wrong bytes
    // from a read that is unstable or still cached — same answer twice is the
    // partition, a different answer twice is not, and they are not the same
    // problem. Cheap, and it runs once, on a path that has already failed.
    addLog('  read-back does not match — reading again…', 'warn');
    const again = await readBack();
    const detail = again === back
      ? `the partition consistently reads ${back || 'nothing'}, expected ${want}`
      : `two reads of the partition disagree (${back || 'nothing'} then `
        + `${again || 'nothing'}), so the read itself is unreliable`;
    return `The write did not take: ${detail}.`
         + (short ? ` ${short}.` : '');
  }

  async function runFlashEmos(c) {
    if (!emosImage) throw new Error('Nothing built yet — run the Build emOS step first.');
    const target = emosTarget || emosRef?.target;
    if (!target) throw new Error('No flash target resolved — re-run the escrow step.');

    // The escrow is a whole-partition read (dd bs=1M with no count), so the
    // reference length IS the partition size. An image larger than it cannot
    // be written, and nothing asserted that — not the builder, not here. It
    // would have failed correctly at the read-back and then blamed the
    // partition, sending the operator to restore a device that was never
    // touched by anything worse than a truncated write. Refuse before writing.
    const maxBootBytes = emosRef ? (emosRef.partSize || emosRef.bytes.length) : 0;
    if (maxBootBytes && emosImage.bytes.length > maxBootBytes) {
      throw new Error(
        `The built image is ${(emosImage.bytes.length/1024/1024).toFixed(1)} MB but the boot `
        + `partition is ${(maxBootBytes/1024/1024).toFixed(1)} MB, so it cannot fit. `
        + 'Nothing has been written and the device is untouched — this is a build '
        + 'problem, not a device one. Re-run Build emOS.');
    }

    // Keep the stock image before slot A is overwritten (#544): emOS has to
    // go in A, and when A holds the only stock image it is copied to B first,
    // through the same verified write. B held nothing worth keeping, and A is
    // not touched unless the copy verified.
    if (emosPlan && emosPlan.ok && emosPlan.preserveDev) {
      if (!emosRef || emosRef.target !== emosPlan.donorDev) {
        throw new Error('The escrowed image is not the one from slot A, so it cannot be '
          + 'copied to slot B. Nothing has been written. Re-run the escrow step.');
      }
      let perr = await _writeBootPartition(
        c, emosPlan.preserveDev, emosRef.bytes, emosRef.md5, 'stock image (copy to slot B)');
      if (perr) {
        addLog(`${perr}`, 'error');
        addLog('Retrying the copy once…', 'warn');
        perr = await _writeBootPartition(
          c, emosPlan.preserveDev, emosRef.bytes, emosRef.md5, 'stock image (copy to slot B, retry)');
      }
      if (perr) {
        throw new Error(`${perr}\n\nSlot A has NOT been touched and still boots stock FireOS. `
          + 'Slot B held no stock image before this, so nothing was lost.');
      }
      addLog('Stock FireOS is now kept in slot B.', 'ok');
    }

    if (emosPlan?.mtd) {
      await _assertCrumpetSession(c, emosPlan, emosRef?.serial || emosPlan.serial, true);
    }

    let err = await _writeBootPartition(
      c, target, emosImage.bytes, emosImage.md5, 'emOS image');
    if (err) {
      // One retry, automatically. The device is already sitting on a boot
      // partition that does not hold what we wanted, so writing the same bytes
      // again cannot make it worse, and a transient eMMC write failure is the
      // likeliest cause of a single bad verify. Once, never in a loop.
      addLog(`${err}`, 'error');
      addLog('Retrying the write once before giving up…', 'warn');
      err = await _writeBootPartition(
        c, target, emosImage.bytes, emosImage.md5, 'emOS image (retry)');
    }
    if (err) {
      if (emosPlan?.mtd) {
        throw new Error(
          `${err}\n\nMode-3 FireOS in slot ${emosPlan.booted.toUpperCase()} was NOT touched `
          + 'and the bootloader BCB still points at it. Use "Restore escrowed boot image" '
          + 'below or retry the flash from this Mode-3 Root-ADB session.');
      }
      throw new Error(
        `${err}\n\nDO NOT REBOOT — the device is still in TWRP and recoverable from `
        + 'here. Use "Restore escrowed boot image" below to put it back; '
        + 'it takes about ten seconds and leaves /data untouched.');
    }
    if (emosPlan?.mtd) {
      // Clear stale rollback metadata on /data/emos before activating a fresh
      // Crumpet install so a prior installation's exhausted boot.state cannot
      // trigger an unwanted rollback on first boot. Fail closed if any remains.
      const clr = (await c.shell(
        'rm -f /data/emos/boot.state /data/emos/update.pending /data/emos/rollback.last 2>&1; '
        + 'if [ -e /data/emos/boot.state ] || [ -e /data/emos/update.pending ] || [ -e /data/emos/rollback.last ]; '
        + 'then echo _CLRRC=1; else echo _CLRRC=0; fi')).trim();
      if (!/_CLRRC=0\b/.test(clr)) {
        throw new Error(
          `Could not clear stale /data/emos rollback state before activating slot `
          + `${emosPlan.target.toUpperCase()} (${clr || 'no output'}). Mode-3 FireOS in slot `
          + `${emosPlan.booted.toUpperCase()} is still active.`);
      }
    }
    // Writing a slot does not select it. Amazon's bootloader picks from the
    // BCB in `misc`, so a verified write can still boot the other slot — which
    // presents as the flash having done nothing at all.
    const slotErr = await _activateBootSlot(c, emosPlan);
    if (slotErr) {
      if (emosPlan?.mtd) {
        throw new Error(
          `${slotErr}\n\nMode-3 FireOS in slot ${emosPlan.booted.toUpperCase()} is still `
          + 'untouched. Use "Restore escrowed boot image" below to put the device back, '
          + `or inspect misc with: ${EM_MTD} --bcb-status`);
      }
      throw new Error(
        `${slotErr}\n\nDO NOT REBOOT — the device is still in TWRP. Use "Restore `
        + 'escrowed boot image" below if you want to put it back, or set the slot '
        + 'by hand from the TWRP terminal with: bcbtool set_active <a|b>');
    }

    addLog('The device is now an emOS device. If anything below goes wrong, '
         + 'restoring the escrowed image takes about ten seconds and leaves '
         + 'everything installed on /data alone.', 'warn');
  }

  // The Echo's serial: the key em_escrow files an escrow under. TWRP sets
  // ro.serialno from the bootloader's androidboot.serialno; the cmdline is
  // read directly when it does not. null when none reads clean.
  async function _readSerial(c) {
    for (const cmd of ['getprop ro.serialno', 'getprop ro.boot.serialno']) {
      const s = ((await c.shell(cmd)) || '').trim();
      if (_SERIAL_RE.test(s)) return s;
    }
    const m = ((await c.shell('cat /proc/cmdline')) || '').match(/androidboot\.serialno=([A-Za-z0-9]{6,32})/);
    return m ? m[1] : null;
  }

  // Tell the controller whose image was just escrowed (em_escrow). Never
  // blocks the run: without a record a restore from the file asks first.
  async function _recordEscrow(serial, md5, size, kind) {
    const fallback = 'a restore from the downloaded file will ask before writing it.';
    if (!serial) {
      addLog(`Could not read the serial, so whose image this is was not recorded; ${fallback}`, 'warn');
      return;
    }
    try {
      const r = await fetch(ingressPath('/api/provision/escrow_record'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
        body: JSON.stringify({ serial, md5, size, kind }),
      });
      if (!r.ok) throw new Error(`HTTP ${r.status}`);
    } catch (e) {
      addLog(`Could not record whose image this is (${e.message}); ${fallback}`, 'warn');
    }
  }

  // Put the device back the way it was found — which is NOT necessarily stock.
  // On a device that has been through the FireOS flow the escrow carries our
  // own permissive cmdline patch (measured 2026-09-06: slot A reads exactly
  // `bootopt=64S3,32N2,64N2 androidboot.selinux=permissive`, slot B still has
  // the untouched FireOS one). What was on the partition is the right thing to
  // put back, so the copy says "escrowed", never "stock".
  //
  // Offered on a flash or first-boot failure rather than printed as a dd
  // command for the operator to run: the
  // escrowed bytes are already in the page, the write path is the same verified
  // one the flash uses, and someone whose device will not boot is not in a good
  // position to be handed homework.
  //
  // `file` overrides the in-page escrow, because a page reload loses emosRef
  // and that is exactly when this is needed — the copy downloaded at step 3 is
  // the same bytes.
  async function restoreEscrowedBoot(file) {
    setRunning(true);
    try {
      const c = adb;
      if (!c) throw new Error('There is no ADB connection. Click Reconnect and try again.');
      const target = emosTarget || emosRef?.target;
      if (!target) {
        throw new Error('No partition target is known in this session. Re-run the '
          + 'Escrow Boot Image step — it only reads, and it resolves the target.');
      }
      let bytes = emosRef?.bytes;
      let md5   = emosRef?.md5;
      if (file) {
        bytes = new Uint8Array(await file.arrayBuffer());
        md5   = await _md5Hex(bytes);
        addLog(`Using ${file.name} (${(bytes.length/1024/1024).toFixed(1)} MB, md5 ${md5}).`);
      }
      if (!bytes) {
        throw new Error('No escrowed image in this session. Choose the '
          + 'echomuse-*.img file downloaded at the escrow step.');
      }
      // The same guard the escrow and the patch step apply. Restoring is the
      // one operation nobody will check afterwards, so a file that is not a
      // boot image must not reach the partition.
      const magic = new TextDecoder().decode(bytes.slice(0, 8));
      if (magic !== 'ANDROID!') {
        throw new Error(`That file does not start with "ANDROID!" `
          + `(got "${magic.replace(/[^\x20-\x7e]/g, '.')}"), so it is not a boot image. `
          + 'Nothing has been written.');
      }
      // Whose image is it (#1345)? An in-page escrow can be stale against a
      // re-plugged Echo; a file can be any Echo's.
      const deviceSerial = await _readSerial(c);
      let check = null, fileShape = null, partShape = null;
      if (file) {
        if (deviceSerial) {
          try {
            const r = await fetch(ingressPath('/api/provision/escrow_check'), {
              method: 'POST',
              headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
              body: JSON.stringify({ serial: deviceSerial, md5 }),
            });
            if (r.ok) check = await r.json();
            else addLog(`The controller could not say whose file this is (HTTP ${r.status}).`, 'warn');
          } catch (e) {
            addLog(`The controller could not say whose file this is (${e.message}).`, 'warn');
          }
        }
        if (!check || check.verdict === 'no_record') {
          fileShape = bootHeaderShape(bytes);
          if (emosPlan?.mtd) {
            try {
              await ensureEmMtd(c);
              const hpath = '/data/local/tmp/emos_hdr.img';
              await c.shell(`${EM_MTD} --mtd-read ${emosPlan.targetPart} ${hpath} >/dev/null 2>&1 || true`);
              partShape = bootHeaderShape(await c.pull(hpath));
              await c.shell(`rm -f ${hpath}`);
            } catch (_) { /* compared as unreadable */ }
          } else {
            await c.shell(`dd if=${target} of=/tmp/emos_hdr.img bs=4096 count=1 2>/dev/null`);
            try { partShape = bootHeaderShape(await c.pull('/tmp/emos_hdr.img')); } catch (_) { /* compared as unreadable */ }
            await c.shell('rm -f /tmp/emos_hdr.img');
          }
        }
      }
      const d = decideRestore({ source: file ? 'file' : 'session', deviceSerial,
        sessionSerial: emosRef?.serial, check, fileShape, partShape, target });
      if (d.refuse) throw new Error(d.refuse);
      if (d.confirm) {
        addLog(d.confirm, 'warn');
        if (!window.confirm(d.confirm)) {
          addLog('Restore cancelled. Nothing has been written.', 'warn');
          return;
        }
      }
      addLog('── RESTORE ESCROWED BOOT IMAGE ──', 'head');
      const mtdRestoreSlot = emosPlan?.mtd ? (emosPlan.origBcbActive || emosPlan.booted) : null;
      if (emosPlan?.mtd) {
        const bcb = await _assertCrumpetSession(c, emosPlan, emosRef?.serial || emosPlan.serial, false);
        if (bcb.active !== mtdRestoreSlot) {
          addLog(`Restoring Amazon rolling BCB to slot ${mtdRestoreSlot.toUpperCase()}…`);
          const set = await c.shell(`${EM_MTD} --bcb-activate ${mtdRestoreSlot} 2>&1; echo "_BCBRC=$?"`);
          const st = await c.shell(`${EM_MTD} --bcb-status 2>&1`);
          const parsed = _parseBcbStatus(st);
          if (!/_BCBRC=0/.test(set) || parsed.active !== mtdRestoreSlot || parsed.validCount !== 1) {
            throw new Error(
              `Could not switch Amazon rolling BCB back to slot ${mtdRestoreSlot.toUpperCase()}: `
              + `${set.trim() || '(no output)'}.`);
          }
          addLog(`Amazon rolling BCB restored to slot ${mtdRestoreSlot.toUpperCase()} (${parsed.line}).`, 'ok');
        }
      }
      const skipMtdWrite = !!(emosPlan?.mtd && !file && emosPlan.donor !== emosPlan.target);
      if (!skipMtdWrite) {
        let err = await _writeBootPartition(c, target, bytes, md5, 'escrowed image');
        if (err) {
          addLog(`${err}`, 'error');
          addLog('Retrying the restore once…', 'warn');
          err = await _writeBootPartition(c, target, bytes, md5, 'escrowed image (retry)');
        }
        if (err) {
          if (emosPlan?.mtd) {
            throw new Error(
              `${err}\n\nThe NAND restore to ${emosPlan.targetPart} did not verify, but misc BCB `
              + `points to untouched Mode-3 slot ${mtdRestoreSlot.toUpperCase()}. From Mode-3 Root-ADB, `
              + `restore with:\n  ${EM_MTD} --mtd-write ${emosPlan.targetPart} <escrowed.img>`);
          }
          throw new Error(`${err}\n\nThe restore did not verify. Do not reboot. The `
            + `device is still in TWRP, and the image can also be written by hand from `
            + `a TWRP shell with:\n  dd if=<your escrowed .img> of=${target}`);
        }
      }
      if (skipMtdWrite) {
        addLog(
          `Mode-3 FireOS in slot ${emosPlan.booted.toUpperCase()} was never overwritten and `
          + `misc BCB points back to slot ${mtdRestoreSlot.toUpperCase()}. To replace `
          + `${emosPlan.targetPart} itself, supply a backup file for ${emosPlan.targetPart}.`, 'ok');
      } else if (emosPlan?.mtd) {
        addLog(`Escrowed image restored and verified on ${emosPlan.targetPart}; misc BCB points `
             + `to slot ${mtdRestoreSlot.toUpperCase()}. Everything on /data is untouched.`, 'ok');
      } else {
        addLog('Escrowed image restored and verified against the partition. The '
             + 'device will boot exactly as it did before this run. Everything '
             + 'installed on /data is untouched.', 'ok');
      }
      setRestored(true);
    } catch (e) {
      addLog(`Restore failed: ${e.message}`, 'error');
    } finally {
      setRunning(false);
    }
  }

  // ── Steps 7 and 8 — the serial console ────────────────────────────────────
  //
  // NOT EXERCISED ON HARDWARE. Everything below is written from the measured
  // behaviour recorded in emos/README.md rather than from a run, and it is the
  // part of this flow most likely to need adjusting in front of a device.

  async function runRebootAndWatch(c) {
    if (!navigator.serial) {
      throw new Error('This browser has no Web Serial API, so the first boot '
        + 'cannot be watched. Chrome or Edge over https (or localhost) is '
        + 'required. The device is flashed — you can reboot it by hand.');
    }
    if (c) {
      addLog('Rebooting into emOS…');
      expectDisconnect.current = true;
      try { await c.shell('reboot'); } catch {}
      try { await c.close(); } catch {}
      setAdb(null);
    }
    // Anchored to the ring rather than to a number of seconds: the port does
    // not exist until emOS itself starts, so "wait N seconds" sends people to
    // an empty picker and makes it read as a fault.
    addLog('The browser will ask for a serial port. It appears as "emOS", and only '
         + 'once the emOS boot starts — that is the ring beginning to fill. An empty '
         + 'picker means the device has not got there yet.', 'warn');

    let port;
    try {
      port = await navigator.serial.requestPort(serialPickerOptions(serialShowAll.current));
    } catch (e) {
      // Cancelled, or the picker timed out before emOS's port appeared.
      if (e?.name === 'NotFoundError') {
        const filtered = !serialShowAll.current;
        serialShowAll.current = true;
        throw new Error('No serial port was chosen. The port appears as "emOS" '
          + 'and only once the emOS boot starts, which is the ring beginning to '
          + 'fill — click Connect Console again once it is there.'
          + (filtered ? ' The next picker lists every serial port, in case this '
                        + 'computer reports the Echo differently.' : ''));
      }
      throw e;
    }
    await port.open({ baudRate: 115200 });
    const con = new _EmosConsole(port, addLog);
    setEmosConsole(con);
    // Everything from here is wrapped so a failure CLOSES the port. Without
    // this, the first failed attempt left it open and every retry died with
    // "Failed to execute 'open' on 'SerialPort': The port is already open" —
    // an error about the browser's port table that says nothing about the
    // device, and which no amount of retrying can clear. Measured 2026-09-06:
    // three attempts lost to it after one genuine failure.
    try {
      await _watchFirstBoot(con);
    } catch (e) {
      setEmosConsole(null);
      try { await con.close(); } catch {}
      throw e;
    }
  }

  async function _watchFirstBoot(con) {
    // ECHO OFF FIRST, ALWAYS. A port opened with default termios echoes
    // everything the device sends back into its own input; the shell then
    // executes its own prompt and every command returns 127. It looks alive,
    // echoes what you type, and runs nothing. Web Serial has no stty to
    // remind you. This cost an evening on 2026-09-04.
    await con.disableEcho();
    const uname = await con.run('uname -a');
    addLog(uname || '(no answer)');
    const osrel = await con.run('cat /etc/os-release 2>/dev/null | head -3');
    // ID=emos at the start of a line, not "emos" anywhere in the reply.
    //
    // A substring match was safe only while nothing else on this console ever
    // said "emOS". The login banner now prints the name and the version, so a
    // loose match could be satisfied by the banner rather than by
    // /etc/os-release — a false positive on the one check that decides whether
    // to keep going after a partition write. The line-anchored form can only
    // be produced by the file.
    if (!/^ID=emos\s*$/m.test(osrel)) {
      throw new Error('The console answered but this does not look like emOS '
        + `(/etc/os-release says "${osrel.trim() || 'nothing'}"), so the flash `
        + 'did not produce the image it should have. Do not configure WiFi on '
        + 'it.\n\nGet the device into TWRP — unplug, hold mute or + (volume '
        + 'up), and plug back in with it held until the ring changes — then '
        + 'either restore your escrowed boot image from there, or run this '
        + 'wizard again.');
    }
    addLog(osrel.trim(), 'ok');
    addLog('emOS is running. WiFi is configured next.', 'ok');
  }

  // Scan from the DEVICE'S OWN RADIO, over the console.
  //
  // The FireOS flow scans over adb; by this point adbd is gone and the console
  // is all there is. Same wpa_cli, same output, same parser — the only new
  // part is the transport, which is why parseScanResults is shared rather than
  // reimplemented.
  //
  // The flags column is the reason this is worth having at all: this radio
  // reports no SAE, so a [SAE] network can never be joined however correct the
  // password is, and a 5GHz-only one is invisible to it. Both present as an
  // unexplained failure when someone types a name from memory.
  async function scanWifiConsole(con) {
    if (!con) throw new Error('No serial console — re-run the Reboot and Watch step.');
    const wpa = 'wpa_cli -p /data/misc/wifi/sockets -i wlan0';
    // Early in the boot the supplicant is not answering yet, so wait for it
    // rather than fail a click the operator could not have known was early.
    for (let i = 0; i < 20 && !/PONG/.test(await con.run(`${wpa} ping`)); i++) {
      if (i === 0) addLog('Waiting for the WiFi radio to come up…');
      await new Promise(r => setTimeout(r, 1000));
    }
    const started = await con.run(`${wpa} scan`);
    // FAIL-BUSY is a scan ALREADY running — typically the supplicant looking
    // for a saved network by itself — not a failure: its results are as good
    // as ours. Seen on the spare 2026-09-18, where the first click failed and
    // the second worked.
    if (/FAIL-BUSY/.test(started)) {
      addLog('A scan is already running — using its results.');
    } else if (!/OK/.test(started)) {
      throw new Error(`wpa_cli would not start a scan (said "${started.trim() || 'nothing'}").`);
    }
    // A scan takes a few seconds; asking too early returns the previous
    // results or none at all.
    await new Promise(r => setTimeout(r, 4000));
    const raw = await con.run(`${wpa} scan_results`, 20000);
    const nets = parseScanResults(raw);
    if (!nets.length) {
      addLog('The scan returned no networks. The radio is up — try again, or '
           + 'type the name if it is hidden.', 'warn');
    }
    return nets;
  }

  // `skipJoin` runs the registration wait alone, for a device that is already
  // on a network — one provisioned before, or moved across from FireOS, whose
  // wpa_supplicant.conf survived on /data. Such a device associates during the
  // previous step and goes straight to the closing sweep, so the operator is
  // watching a finished boot while this step waits for WiFi it already has.
  async function runEmosWifi(skipJoin) {
    const con = emosConsole;
    if (!con) throw new Error('No serial console — re-run the Reboot and Watch step.');
    if (skipJoin) {
      const st = await con.run(
        'wpa_cli -p /data/misc/wifi/sockets -i wlan0 status');
      if (!/wpa_state=COMPLETED/.test(st)) {
        throw new Error('Not skipping: the device reports '
          + `${(st.match(/wpa_state=\S+/) || ['nothing readable'])[0]}, so it is `
          + 'not on a network. Pick one above and join it.');
      }
      // Associated is not reachable. Without an address nothing gets to the
      // controller, and the registration wait below would simply time out.
      const ip = (await con.run(
        'ip addr show wlan0 | grep "inet " | while read a b c; do echo ${b%/*}; done')).trim();
      if (!/\d+\.\d+\.\d+\.\d+/.test(ip)) {
        throw new Error('Not skipping: the device is associated but has no IP '
          + 'address, so nothing can reach the controller. Join a network above.');
      }
      const ssidRaw = (st.match(/^ssid=(.+)$/m) || [])[1];
      addLog(`Already on "${ssidRaw ? ssidRaw.replace(/\r$/, '') : '?'}" (${ip}) `
           + '— skipping WiFi setup.', 'ok');
    } else {
    const ssidB = ssidBytesFor(wifiSsid || '');
    const bad = _ssidProblem(ssidB) || _pskProblem(wifiPsk);
    if (bad) throw new Error(bad);
    // Hex only, so nothing the operator typed ever reaches the console's
    // shell: an SSID or password with a quote in it used to break the command.
    const ssidHex = _bytesHex(ssidB);
    const pskHex = wifiPsk ? await _wpaPsk(wifiPsk, ssidB) : '';

    addLog(`Joining ${wifiSsid}…`);
    // Every call carries -p. wpa_cli defaults to /var/run/wpa_supplicant and
    // emOS's supplicant is started with -p/data/misc/wifi/sockets (init.c:1202,
    // and the same path the FireOS flow uses), so without it every command
    // fails with "Failed to connect to non-global ctrl_ifname: wlan0". Found
    // by hand on the console 2026-09-06, before this step had ever run — it
    // would have failed on its first call.
    //
    // wpa_cli against emOS's own supplicant — the real radio, so a network
    // this hardware cannot join fails here rather than after a flash. Note
    // this radio reports no SAE, so it genuinely cannot do WPA3 (#82).
    const id = (await con.run('wpa_cli -p /data/misc/wifi/sockets -i wlan0 add_network')).trim().split('\n').pop().trim();
    if (!/^\d+$/.test(id)) throw new Error(`wpa_cli would not add a network (said "${id}").`);
    // Every set_network is checked: a refused one used to pass silently and
    // surface 30s later as "did not associate".
    const setNet = async (field, value) => {
      const r = await con.run(`wpa_cli -p /data/misc/wifi/sockets -i wlan0 set_network ${id} ${field} ${value}`);
      if (!/OK/.test(r)) throw new Error(`wpa_cli refused ${field}: ${r.trim() || 'no answer'}`);
    };
    await setNet('ssid', ssidHex);
    if (pskHex) await setNet('psk', pskHex);
    else await setNet('key_mgmt', 'NONE');
    // Probe by name always, or a network hidden after setup is never found.
    await setNet('scan_ssid', '1');
    const en = await con.run(`wpa_cli -p /data/misc/wifi/sockets -i wlan0 enable_network ${id}`);
    if (!/OK/.test(en)) throw new Error(`wpa_cli refused to enable the network: ${en.trim()}`);

    // save_config keeps NOTHING without update_config=1 in the conf, and says
    // OK either way — so the device would join now and forget on reboot.
    const saved = await con.run('wpa_cli -p /data/misc/wifi/sockets -i wlan0 save_config');
    if (!/OK/.test(saved)) {
      addLog('wpa_cli could not save the network, so this will be forgotten on '
           + 'reboot. Check update_config=1 in wpa_supplicant.conf.', 'warn');
    }
    // Flush it. save_config returns as soon as wpa_supplicant has written and
    // closed the file, and the bytes then sit in page cache for up to ~30s —
    // so a user who unplugs the Echo in that window loses the network they
    // just configured and has to do it again over a console.
    //
    // Pulling the power IS the normal shutdown on a smart speaker; nothing
    // here may depend on a graceful one, and "run sync first" is not advice we
    // are entitled to give. wpa_supplicant writes this file, not us, so this
    // is the only place we can make it durable.
    await con.run('sync');

    // Prove it associates BEFORE leaving it in the config.
    //
    // save_config above has already written it, so a wrong SSID or PSK is
    // persisted and the device retries it for ever — recoverable only over a
    // console, which is the thing this step exists to avoid needing. And
    // retrying the step calls add_network again, so each attempt stacked
    // another entry.
    // COMPLETED is not enough on its own, because add_network ADDS: a device
    // that already had a saved network — one provisioned before, or carried
    // across from FireOS on /data — now has two enabled entries, and
    // wpa_supplicant picks. So the operator retypes their network, the device
    // associates to the OLD one, wpa_state reads COMPLETED, and the step goes
    // green having changed nothing they asked for.
    //
    // Matched on the ssid wpa_cli reports against the ssid asked for, hex
    // against hex: `status` prints the SSID with non-printables escaped and
    // the panel accepts arbitrary bytes, so comparing display text would
    // disagree with itself on exactly the names #586 was about.
    addLog('Waiting for the network to come up…');
    let joined = false;
    let onSsid = null;
    for (let i = 0; i < 12 && !joined; i++) {
      await new Promise(r => setTimeout(r, 2500));
      const st = await con.run(
        'wpa_cli -p /data/misc/wifi/sockets -i wlan0 status');
      const state = (st.match(/wpa_state=(\S+)/) || [])[1];
      const raw   = (st.match(/^ssid=(.+)$/m) || [])[1];
      onSsid = raw ? _bytesHex(_wpaUnescape(raw.replace(/\r$/, ''))) : null;
      addLog(`  wpa_state=${state || '?'}`
           + (onSsid ? ` ssid=${_ssidText(_hexBytes(onSsid))}` : ''));
      joined = state === 'COMPLETED' && onSsid === ssidHex;
    }
    // Associated, but to something else. Removing OUR entry is right: the
    // other network is the one that works, and it was here first.
    if (!joined && onSsid && onSsid !== ssidHex) {
      await con.run(`wpa_cli -p /data/misc/wifi/sockets -i wlan0 remove_network ${id}`);
      await con.run('wpa_cli -p /data/misc/wifi/sockets -i wlan0 save_config');
      await con.run('sync');
      throw new Error(
        `The device associated to "${_ssidText(_hexBytes(onSsid))}" rather than `
        + `"${wifiSsid}" — it already had that network saved and preferred it. `
        + `"${wifiSsid}" has been removed again, so nothing has changed.\n\n`
        + 'If the network it is on is the one you want, click '
        + '"Skip (already connected)". To force the new one, remove the old '
        + 'entry over the console first: wpa_cli -p /data/misc/wifi/sockets '
        + '-i wlan0 list_networks, then remove_network <id> and save_config.');
    }
    if (!joined) {
      addLog('Not associating — removing the network so the device is not left '
           + 'retrying it for ever.', 'warn');
      await con.run(`wpa_cli -p /data/misc/wifi/sockets -i wlan0 remove_network ${id}`);
      await con.run('wpa_cli -p /data/misc/wifi/sockets -i wlan0 save_config');
      await con.run('sync');
      throw new Error(
        `The device did not join "${wifiSsid}" within 30s, and the network has `
        + 'been removed again. Check the name and password. Note this radio '
        + 'cannot join WPA3 — it reports no SAE — so a WPA3-only network will '
        + 'never associate however correct the password is.');
    }

    }

    addLog('Waiting for the device to register with the controller…');
    // Association is not the success condition. A device can be perfectly on
    // the network and running nothing; only registration proves EchoMuse was
    // installed, its credentials are right, and the assistant actually runs.
    // Success is THIS device having REGISTERED, asked by serial, and the
    // evidence is firmware_ver rather than `connected`.
    //
    // A device pending approval is not connected and cannot become connected:
    // em_controller records it with upsert_device_seen, sends {"type":
    // "pending"} and CLOSES the socket, so it never enters _devices and
    // `connected` stays false until somebody approves it. Waiting on that is a
    // deadlock — the wizard would be waiting for the very thing it exists to
    // tell the operator to go and do.
    //
    // firmware_ver is the right signal: ensure_device_token leaves it NULL
    // when it creates the row to hold the TLS token at step 4, and only
    // upsert_device_seen sets it, which only a real registration reaches. So
    // it means "this device has actually talked to the controller" regardless
    // of approval.
    //
    // Two earlier versions of this were wrong. "A device_id appeared that was
    // not in the list when the wizard opened" matched the credential row that
    // proves nothing, or never matched if the serial was already on file.
    // Then `connected` deadlocked. Both found on 3611NF, 2026-09-06.
    const deadline = Date.now() + 120000;
    let seen = null;
    while (Date.now() < deadline) {
      await new Promise(r => setTimeout(r, 5000));
      // /api/devices returns a bare ARRAY, not {devices: [...]}. Reading
      // .devices off it yielded undefined and the `|| []` made that an empty
      // list on every pass — so this loop never examined a single device, and
      // three successive rewrites of the condition below were all debugging a
      // predicate that was never evaluated against anything. Two other call
      // sites in this file use the response directly as an array; checking one
      // of them would have settled it in seconds.
      let list = [];
      try { list = await API.get('/api/devices') || []; } catch {}
      if (!Array.isArray(list)) list = list.devices || [];
      seen = list.find(d => (d.connected || d.firmware_ver)
        && (!provSerial || (d.device_id || '').includes(provSerial)));
      if (seen) break;
      // The address, not the association. wpa_state has said COMPLETED since
      // before this loop started, so repeating it says nothing — a device
      // that associates and never gets an address looks identical, and that
      // is the failure this wait is actually exposed to.
      const ip = (await con.run(
        "ip addr show wlan0 | grep 'inet '")).trim().split(/\s+/)[1] || '';
      addLog(`  ${ip ? `address ${ip}, waiting for it to register`
                     : 'associated, still no address'}`);
    }
    if (!seen) {
      throw new Error('The device did not register within two minutes. It may be '
        + 'on the network without EchoMuse running. Check the console for what '
        + 'the device is doing. To start over, get it into TWRP — unplug, hold '
        + 'mute or + (volume up), and plug back in with it held until the ring '
        + 'changes — and run this wizard again.');
    }
    addLog(`Registered as ${seen.label || seen.device_id}`
         + `${seen.firmware_ver ? ` running ${seen.firmware_ver}` : ''}.`, 'ok');
    addLog('── PROVISIONING COMPLETE ──', 'head');
    addLog('This Echo is running emOS and has reached the controller.', 'ok');
    if (!seen.approved) {
      addLog('NEXT: approve it on the Devices page — it connects within a few '
           + 'seconds of being approved.', 'warn');
    }
    addLog('THEN: add it in Home Assistant. It is offered as an ESPHome device '
         + 'under Settings → Devices & services, and until that is done the '
         + 'wake word fires with nothing behind it to answer.', 'warn');
  }

  // ── Step executor ──
  async function runInstallOwwAssets(c) {
    // Pushed over USB rather than through the shell plane: a freshly-flashed
    // device is not connected to the controller yet, and 15MB of base64
    // heredoc would be slow. Same bytes and same destination as the field
    // path — only the transport differs.
    const assetTools = await deviceTools(c);
    addLog('Fetching wake word assets from controller…');
    const manifest = await API.get('/api/provision/oww_assets');
    (manifest.problems || []).forEach(p => addLog(`  ⚠ ${p}`, 'error'));
    if (!manifest.assets || manifest.assets.length === 0) {
      throw new Error('Controller has no wake word assets to install. '
        + 'Its image may predate them — rebuild or update the controller.');
    }

    await c.shell(`su -c "mkdir -p ${manifest.dir}"`);
    for (const a of manifest.assets) {
      addLog(`Pushing ${a.name} (${(a.size/1024/1024).toFixed(1)} MB)…`);
      const resp = await fetch(ingressPath(`/api/provision/oww_asset/${encodeURIComponent(a.name)}`),
                               { headers: { Authorization: `Bearer ${token}` } });
      if (!resp.ok) throw new Error(`Controller returned ${resp.status} fetching ${a.name}.`);
      const buf = await resp.arrayBuffer();
      // Staged in /sdcard because adb cannot write under /data directly, then
      // moved with su — the same two-step the binary install uses.
      await c.push('/sdcard/em_oww_asset', new Uint8Array(buf),
        pct => setProgress({ label: `Uploading ${a.name}`, pct }));
      setProgress(null);

      // md5 is the only definition of success: a truncated push produces a
      // file of plausible size that fails later at dlopen, with an error that
      // names nothing useful.
      const got = (await c.shell(`su -c "${assetTools.md5sum} /sdcard/em_oww_asset" 2>/dev/null`)).trim().split(/\s+/)[0];
      if (got !== a.md5) {
        await c.shell('su -c "rm -f /sdcard/em_oww_asset"');
        throw new Error(`${a.name} arrived corrupted (md5 ${got || 'unreadable'}, expected ${a.md5}).`);
      }
      // The md5 above proves the bytes reached /sdcard, which is NOT where they
      // have to end up. The move was unchecked and the tick was printed either
      // way, so a full /data or a broken su logged fifteen megabytes of
      // successful pushes and installed nothing — the failure then surfaces at
      // dlopen on the device, naming nothing useful. Hash the destination.
      const moveOut = (await c.shell(
        `su -c "mv /sdcard/em_oww_asset ${manifest.dir}/${a.name} && chmod 644 ${manifest.dir}/${a.name}" 2>&1`)).trim();
      if (moveOut) addLog(`  → ${moveOut}`);
      const landed = (await c.shell(
        `su -c "${assetTools.md5sum} ${manifest.dir}/${a.name}" 2>/dev/null`)).trim().split(/\s+/)[0];
      if (landed !== a.md5) {
        throw new Error(`${a.name} did not land in ${manifest.dir} `
          + `(md5 ${landed || 'unreadable'}, expected ${a.md5}). Check free space on /data.`);
      }
      addLog(`  ✓ ${a.name}`);
    }
    addLog('Wake word assets installed. Where the wake word runs is set per '
         + 'device under Config → Wake word.', 'ok');

    // The finishing reboot lives in the LAST step, deliberately — it closes
    // the ADB connection, so any step after it can never run. Keeping it on
    // the success path (not in a finally) means a failure above leaves the
    // connection alive and the Retry button usable.
    //
    // In the emOS flow this step is FOURTH of nine, not last: rebooting here
    // would drop the connection and strand the build, flash and console steps
    // exactly as the wake word step was stranded in 2026-07-31. The reboot
    // there belongs to Reboot and Watch, which is the last step that has a
    // device to reboot.
    if (isEmos) {
      addLog('Staying in recovery — the image is built and flashed next.', 'ok');
      return;
    }
    addLog('Rebooting device to finish provisioning…');
    expectDisconnect.current = true;
    try { await c.shell('su -c reboot'); } catch {}
    await c.close();
    setAdb(null);
    addLog('Device rebooting. It will appear in the controller dashboard within ~30s via mDNS.', 'ok');
  }

  async function runStep(stepIdx, useLatest) {
    // Captured up front. If the cable is pulled mid-step the handler above
    // bumps this and has already set the UI to a usable state, so everything
    // below must become a no-op — including the failure path, which would
    // otherwise spend ~100s probing a device that is not there.
    const epoch = stepEpoch.current;
    const abandoned = () => epoch !== stepEpoch.current;

    // Every button runs the step it is drawn on. One that names another step,
    // or none, is a wizard bug: #1183 dropped a step and left the emOS
    // buttons on their old numbers, so "Flash emOS" ran Reboot and Watch with
    // nothing flashed, and Configure WiFi's Connect named a step that no longer
    // existed and hung on "Working on this step" (41C8, 2026-11-15). Refused
    // here, before anything runs or the step is marked.
    if (!STEPS[stepIdx] || stepIdx !== step) {
      addLog(`Error: wizard bug — asked to run step ${stepIdx + 1} from step `
           + `${step + 1}. Nothing has been run. Please report this.`, 'error');
      return;
    }

    setRunning(true);
    setStepError('');
    markStep(stepIdx, 'running');
    // One banner per step. The transcript is the only record of a provision
    // and people paste it when something goes wrong — without these it is a
    // single 200-line stream with no way to tell which step a message
    // belongs to, or which one a failure happened in.
    addLog(`── ${stepIdx + 1}/${STEPS.length}  ${STEPS[stepIdx].label.toUpperCase()} ──`, 'head');
    let c = adb;
    try {
      // Every step but the connection steps needs a live handle. Passing a
      // null one through produced an error naming a property of undefined,
      // which says nothing about the cable having been unplugged.
      //
      // The emOS serial steps are exempt: by then the device is running emOS
      // and adbd is gone, so there is no ADB connection to be missing and
      // demanding one would refuse every run at step 7.
      const needsAdb = !CONNECT.has(stepIdx)
                    && !(isEmos && _EMOS_SERIAL_STEPS.has(stepIdx));
      if (needsAdb && !c) {
        throw new Error('There is no ADB connection. Click Reconnect, pick the '
                      + 'device from the USB picker, then Retry this step.');
      }
      // The mode the device is actually in, checked against the mode this step
      // needs, on EVERY run. _STEP_MODE existed before this and was consulted
      // in exactly one place — reconnectAdb — where a mismatch only logged a
      // line and left Retry enabled, so a TWRP step could still be run against
      // Android. That was the wrong shape twice over: pulling the cable powers
      // the Dot off and a replug is a cold boot into Android, so arriving in
      // the wrong mode is the NORMAL consequence of the recovery the wizard
      // invites; and in Android /dev/block/other-boot is amonet's unlock
      // payload rather than a kernel. classifyBootTarget refuses that write,
      // but it was the only thing standing in front of it, and a guard is
      // worth more when it is not the last one. Steps run over the serial
      // console have no ADB handle and are exempt via needsAdb.
      const wantMode = (crumpetDirectRef.current && STEP_MODE[stepIdx] === 'twrp')
        ? 'android' : STEP_MODE[stepIdx];
      const gotMode  = _bannerMode(c?.banner);
      if (needsAdb && wantMode && gotMode !== 'unknown' && gotMode !== wantMode) {
        throw new Error(
          `This step runs in ${_MODE_NAME[wantMode]}, but the device is in `
          + `${_MODE_NAME[gotMode]} (banner "${c.banner}"). Nothing has been run. `
          + (wantMode === 'twrp'
              ? 'Unplug, hold mute or + (volume up), and plug back in with it held '
                + 'until the ring changes, then Reconnect. Which button depends on '
                + 'your amonet version — R0rt1z2\'s XDA thread has it.'
              : 'Reboot the device to Android and Reconnect.'));
      }
      if (isEmos) switch (STEPS[stepIdx].id) {
        case 'connect_android': c = await runConnectAndroid(); break;
        case 'connect_twrp':    c = await runConnectTwrp();
                                if (wipeData) await runWipeData(c); break;
        case 'escrow_boot':     await runEscrowBoot(c); break;
        // Every TWRP step prepares its own environment rather than inheriting
        // step 2's. The su shim and the /sdcard symlink both live in the
        // recovery ramdisk, so a Reconnect between steps — which the operator
        // is invited to do on any failure — silently takes them away, and the
        // steps below are the shared FireOS ones that assume both. It is
        // idempotent and costs three shell round trips.
        case 'install_em':      await prepareTwrpForInstall(c);
                                await ensureWifiNvram(c);
                                await runInstallEchoMuse(c, binaryFile, useLatest); break;
        case 'build_emos':      await runBuildEmos(useLatest); break;
        case 'flash_emos':      await runFlashEmos(c); break;
        case 'reboot_watch':    await runRebootAndWatch(c); break;
        case 'wifi_register':   await runEmosWifi(useLatest); break;
      }
      else switch (stepIdx) {
        case  0: c = await runConnectAndroid(); break;
        case  1: c = await runConnectTwrp(); break;
        case  2: await ensureF1r30s(c); await runPatchBoot(c); break;
        case  3: await runInstallMagisk(c, magiskFile); break;
        case  4: await runPreseedDb(c); break;
        case  5: await runReboot(c); break;
        case  6: c = await runReconnect(); break;
        case  7: await runVerifyRoot(c); break;
        case  8: await runDisableAlexa(c); break;
        case  9: await runDebloat(c); break;
        case 10: await runConfigWifi(c, wifiSsid, wifiPsk); break;
        case 11: await runInstallEchoMuse(c, binaryFile, useLatest); break;
        case 12: await runInstallOwwAssets(c); break;
      }
      if (abandoned()) return;
      markStep(stepIdx, 'done');
      if (stepIdx < STEPS.length - 1) setStep(stepIdx + 1);
    } catch (e) {
      // A step abandoned mid-flight may still throw on its way out, once the
      // transport notices. The UI already says what happened; saying it again
      // in the language of whatever call happened to fail is noise.
      if (abandoned()) return;
      // The in-flight transfer can also throw BEFORE the disconnect event
      // arrives — the two race, and on a real run the throw won. That put
      // "Failed to execute 'transferOut' on 'USBDevice'" in the transcript as
      // though it were a provisioning failure, and then sent the diagnostics
      // probes at a device that was no longer plugged in. Take the same exit
      // the listener would have.
      if (_isDisconnectError(e)) {
        abandonStep('Device disconnected. The step was abandoned — reconnect and retry.', stepIdx);
        setAdb(null);
        return;
      }
      // A device already on record is a choice for the operator, not a
      // failure (Wil, 2026-11-15): amber, no "Error:". The step still stops
      // so the choice below is made before anything runs.
      if (e.matchedDeviceId) addLog(e.message, 'warn');
      else addLog(`Error: ${e.message}`, 'error');
      setStepError(e.message || String(e));
      markStep(stepIdx, 'error');
      if (e.matchedDeviceId) setDuplicateDeviceId(e.matchedDeviceId);
      if (e.needsF1r30s) setNeedF1r30s(true);
      // Collect device state while it is still the state that failed. A
      // duplicate-device stop is our own bookkeeping and has nothing to ask
      // the device about.
      if (!e.matchedDeviceId) await captureDiagnostics(stepIdx, e);
      // Clear the file selection on failure — forces a deliberate reselect
      // before retry rather than silently re-flashing whatever was picked
      // last time (which, on a hash-mismatch failure, is the wrong file).
      // Keyed off the step ID rather than its number: the two flows put
      // Install EchoMuse at 11 and at 3, and a hardcoded index silently
      // clears the wrong thing on the other one.
      const failedId = STEPS[stepIdx]?.id;
      if (failedId === 'install_magisk') setMagiskFile(null);
      if (failedId === 'patch_boot') setF1r30sFile(null);
      if (failedId === 'install_em') setBinaryFile(null);
    }
    if (!abandoned()) setRunning(false);
  }

  // Auto-advance steps that need no user input once adb is connected.
  // Step 8 (disable_alexa) is now before WiFi so Alexa can't phone home.
  // Step 9 (debloat) rides the same connected-and-rooted state.
  useEffect(() => {
    // Step 12 (wake word assets) auto-runs: it needs no input, and making it
    // a button people can leave unpressed defeats the point of it being
    // mandatory.
    //
    // emOS: escrow and build auto-run. The build writes
    // nothing to the device — it is the controller repacking the escrowed
    // image — and it takes the init from the latest emOS release, so there is
    // nothing to ask for. If no release is published it fails with something
    // to act on and the picker below is still there.
    //
    // The flash and the two serial steps stay manual, deliberately: each
    // is a partition write or a reboot, and neither should begin while nobody
    // is looking.
    const autoSteps = isEmos ? new Set([_E.escrow_boot, _E.build_emos]) : new Set([2, 4, 7, 8, 9, 12]);
    // Connect to TWRP runs itself when the device is ALREADY in TWRP.
    //
    // Step 1 keeps its handle when it finds the device in recovery, so step 2
    // has nothing left to do but confirm what step 1 just said — and asking
    // for a click to be told "still connected" is a button whose only possible
    // outcome is yes. It stays manual in every other case, because then it
    // genuinely means "I have got the device into TWRP, go and look".
    const alreadyThere = isEmos && step === _E.connect_twrp && adb
                      && (_bannerMode(adb.banner) === 'twrp' || crumpetDirectRef.current);
    if ((!autoSteps.has(step) && !alreadyThere)
        || running || restored || stepState[step] !== 'pending') return;
    // The emOS build's default source is the release, so the auto path has to
    // say so — `useLatest` is undefined otherwise and it would ask for a file
    // nobody has chosen.
    if (adb) { runStep(step, isEmos && step === _E.build_emos); return; }
    // An auto step with no connection used to be a no-op, so the wizard sat on
    // it looking busy forever — which is exactly how the wake word asset step
    // failed on 2026-07-31, reached only after the previous step had rebooted
    // the device out from under it. A step that cannot start must SAY so.
    addLog(`"${STEPS[step].label}" needs an ADB connection and there isn't one — `
         + `the previous step disconnected the device. Reconnect and click Retry.`, 'error');
    markStep(step, 'error');
  }, [step, running, adb, restored]);

  const cur    = STEPS[step];
  const isDone = step === STEPS.length - 1 && stepState[step] === 'done';
  const doneCount = stepState.filter(s => s === 'done').length;
  // +0.35 for a running step is deliberate: it nudges the bar off the
  // completed count so an in-flight step reads as progress rather than as a
  // stall, but stays well under a full step so a step that hangs is still an
  // obvious non-finish. It is a human-chosen fraction, not a derived figure.
  const progressPct = Math.min(100, ((doneCount + (running ? 0.35 : 0)) / STEPS.length) * 100);
  const upcoming = STEPS.slice(step + 1, step + 3);
  const stepFailed = !running && stepState[step] === 'error';
  // Evaluated per render rather than held in state: a browser relaunched with
  // the flag set is a new page load, so there is nothing to invalidate.
  const usbBlocked = webUsbBlocked();
  const statusColors = { pending: 'var(--muted)', running: 'var(--accent)', done: 'var(--ok)', error: 'var(--warn)' };
  const statusIcons  = { pending: '○', running: '◌', done: '●', error: '✕' };

  function recoveryHint() {
    if (step === 0 && duplicateDeviceId) {
      return 'Keeping the record keeps its port, config and Home Assistant '
           + 'entities. Deleting it removes them.';
    }
    if (cur.id === 'patch_boot' && needF1r30s) {
      return 'f1r30s.zip is the file from R0rt1z2\'s XDA thread that was '
           + 'installed when this Echo was unlocked.';
    }
    if (CONNECT.has(step)) {
      return adb
        ? 'The USB link is up but this step failed — click Retry to run it again.'
        : 'Pick the device from the USB picker, then click Retry.';
    }
    // The serial steps have no ADB at all — the device rebooted out of TWRP to
    // get here — so the generic "use Reconnect" advice below points at a
    // control that cannot help, on the step people most often get stuck at.
    if (cur.id === 'reboot_watch') {
      return 'Click Connect Console and pick the device\'s serial port. If the '
           + 'picker is empty, the device is still booting — wait for the ring '
           + 'to settle and click again.';
    }
    if (INPUT_STEPS.has(cur.id)) {
      return diagnostics
        ? 'Fix the input above, then retry. If it keeps failing, download diagnostics and attach them to your issue.'
        : 'Fix the input above and retry. Reconnect if the device was unplugged.';
    }
    if (diagnostics) {
      return 'Click Retry first. If it fails again, download diagnostics — the transcript is included.';
    }
    return 'Click Retry to run this step again. Use Reconnect if the cable was unplugged.';
  }

  return (
    /* Same overlay + frame treatment as the Detail and Settings modals —
       warm blurred backdrop, fixed 900×700 frame, gradient header band,
       circular close button. */
    <div style={{
      position: 'fixed', inset: 0, zIndex: 200,
      background: 'rgba(180,176,168,0.5)', display: 'flex', alignItems: 'center', justifyContent: 'center',
      backdropFilter: 'blur(8px)',
    }}>
      <div style={{
        background: 'linear-gradient(170deg,var(--raised),var(--surface))', border: '1px solid var(--border)',
        borderRadius: 16, width: 'min(900px,95vw)', height: 'min(700px,90vh)',
        display: 'flex', flexDirection: 'column', overflow: 'hidden',
        boxShadow: '0 24px 80px rgba(0,0,0,0.3),0 2px 0 var(--sheen) inset',
        animation: 'fadeIn 0.15s ease',
      }}>

        {/* Header */}
        <div style={{ background: 'linear-gradient(180deg,var(--card),var(--bg))', borderBottom: '1px solid var(--border-hard)', padding: '20px 24px 16px', boxShadow: '0 1px 0 var(--sheen) inset', display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <div>
            <div style={{ fontFamily: "'DM Sans',sans-serif", fontSize: 22, fontWeight: 600, color: 'var(--text)', letterSpacing: '-0.02em' }}>Provision an Echo</div>
            <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', letterSpacing: '0.12em', textTransform: 'uppercase', marginTop: 4 }}>Chrome or Edge · micro-USB data cable · unlocked Echo</div>
          </div>
          <CircleButton onClick={onClose} title="Close">×</CircleButton>
        </div>

        <div style={{ display: 'flex', flex: 1, overflow: 'hidden', minHeight: 0 }}>

          {/* Step list + overall progress */}
          <div style={{ width: 196, borderRight: '1px solid var(--border)', background: 'var(--hairline)', display: 'flex', flexDirection: 'column', flexShrink: 0 }}>
            <div className="em-wizard-progress">
              <div className="em-wizard-progress__track">
                <div className="em-wizard-progress__fill" style={{ width: `${progressPct}%` }}/>
              </div>
              <div className="em-wizard-progress__label">
                {doneCount} of {STEPS.length} complete · step {step + 1}
              </div>
            </div>
            <div className="em-wizard-scroll" style={{ flex: 1, overflowY: 'auto', padding: '6px 0 12px' }}>
             {STEPS.map((s, i) => {
              const st = stepState[i]; const active = i === step;
              return (
                <div key={s.id}
                  className={[
                    'em-wizard-step',
                    active && 'em-wizard-step--active',
                    st === 'done' && 'em-wizard-step--done',
                    st === 'error' && 'em-wizard-step--error',
                    st === 'pending' && 'em-wizard-step--pending',
                  ].filter(Boolean).join(' ')}
                  style={{ opacity: running && !active && st !== 'done' ? 0.55 : undefined }}>
                  <span className="em-wizard-step__num">{i + 1}</span>
                  <span className="em-wizard-step__icon" style={{ color: statusColors[st] }}>{statusIcons[st]}</span>
                  <span className="em-wizard-step__label">{s.label}</span>
                </div>
              );
            })}
            </div>
          </div>

          {/* Content */}
          <div style={{ flex: 1, display: 'flex', flexDirection: 'column', overflow: 'hidden', padding: '18px 22px 14px' }}>

            {/* The step's own content SCROLLS, and the transcript below keeps
                a floor. Both used to sit in one clipped column of fixed
                height, so a tall step pushed its own button off the bottom:
                the WebUSB warning on step 0 and the first-boot guide on the
                emOS console step each left the button barely clickable (UAT
                2026-09-27). */}
            <div className="em-wizard-scroll" style={{ flex: '0 1 auto', minHeight: 0, overflowY: 'auto' }}>

            {/* Step title + desc */}
            <div style={{ marginBottom: 12 }}>
              <div style={{ fontFamily: "'DM Sans',sans-serif", fontSize: 14, fontWeight: 600, color: 'var(--text)', marginBottom: 4 }}>
                {step + 1}. {cur.label}
              </div>
              <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)', lineHeight: 1.6 }}>{cur.desc}{isEmos && cur.id === 'connect_twrp' && wipeData && ' Then wipes /data and /cache.'}</div>
            </div>

            {/* After a restore the run is over: every step control is hidden
                and this is all that is offered. See `restored`. */}
            {restored && (
              <div style={{ margin: '6px 0 10px', display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 11, color: 'var(--ok)', lineHeight: 1.7 }}>
                  Device restored. Reboot it from TWRP (Reboot → System), then start the wizard again.
                </div>
                <div><Pill accent onClick={onClose}>Close</Pill></div>
              </div>
            )}

            {!restored && (<>
            {/* WebUSB pre-flight. Shown on step 0 rather than at the first
                click, because the point is to be read before a device is
                unboxed — the throw in requestDevice says the same thing to
                somebody already holding a cable. Both fixes are named; there
                is no third one, and nothing here can be worked around in
                code. */}
            {step === 0 && usbBlocked && (
              <div className="em-panel" style={{ marginBottom: 12, borderColor: 'var(--warn)' }}>
                <p style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)', lineHeight: 1.6, margin: 0 }}>
                  <strong>{usbBlocked.why}</strong> {usbBlocked.fix}
                </p>
              </div>
            )}

            {/* emOS is the only install offered (Wil, 2026-11-15; decided
                2026-11-10). The FireOS flow is still reachable by
                `?flow=fireos` for support until its code is removed, and that
                URL is the only way in, so no picker is drawn. The wipe toggle
                stays: step 0 only, and gone once anything has run. */}
            {step === 0 && !flowLocked && isEmos && (
              <div style={{ marginBottom: 12 }}>
                <Toggle label="Wipe data and cache first"
                  sub={wipeData
                    ? 'Erases /data and /cache in TWRP: WiFi, settings and anything installed. Cannot be undone.'
                    : 'Off: the device keeps its data.'}
                  value={wipeData} onChange={setWipeData}/>
              </div>
            )}

            {upcoming.length > 0 && !isDone && !stepFailed && (
              <div className="em-wizard-upcoming">
                <div className="em-label" style={{ marginBottom: 6 }}>Up next</div>
                {upcoming.map(s => (
                  <div key={s.id} className="em-wizard-upcoming__item">
                    <span className="em-wizard-upcoming__name">{s.label}</span>
                    <span className="em-wizard-upcoming__desc">{s.desc}{isEmos && s.id === 'connect_twrp' && wipeData && ' Then wipes /data and /cache.'}</span>
                  </div>
                ))}
              </div>
            )}

            {running && (
              <div className={'em-wizard-status' + (waiting ? ' em-wizard-status--wait' : '')}>
                <span className="em-wizard-status__dot"/>
                <span>
                  {waiting
                    ? 'Waiting on the device — this can take several minutes and is normal.'
                    : 'Working on this step…'}
                </span>
              </div>
            )}

            {/* ── Step-specific controls ── */}

            {/* Steps 0, 1, 6: connect / reconnect buttons */}
            {CONNECT.has(step) && stepState[step] === 'pending' && !running && (
              <div style={{ marginBottom: 10 }}>
                <Pill disabled={!!usbBlocked} onClick={() => runStep(step)}>
                  {step === 0 ? 'Connect Device' : step === 1 ? 'Connect to TWRP' : 'Reconnect Device'}
                </Pill>
              </div>
            )}

            {/* Step 5: reboot button (FireOS flow only — emOS step 5 builds the image) */}
            {!isEmos && step === 5 && stepState[5] === 'pending' && !running && (
              <div style={{ marginBottom: 10 }}>
                <Pill onClick={() => runStep(5)}>Reboot to Android</Pill>
              </div>
            )}

            {/* Step 3: Magisk zip file picker — stays visible through error so a
                different file can be picked, not just gone after one attempt */}
            {!isEmos && step === 3 && stepState[3] !== 'done' && !running && (
              <div style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 8 }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--text2)', letterSpacing: '0.08em' }}>
                  {stepState[3] === 'error' ? 'SELECT A DIFFERENT FILE' : 'MAGISK-V17.3.ZIP'}
                </div>
                <input
                  type="file" accept=".zip"
                  onChange={e => setMagiskFile(e.target.files[0])}
                  style={{ fontFamily: "'DM Mono',monospace", fontSize: 11 }}
                />
                {!!magiskFile && <Pill onClick={() => runStep(3)}>Flash Magisk</Pill>}
              </div>
            )}

            {/* Step 11: EchoMuse binary — custom upload or latest from controller.
                Stays visible through error so a different file/source can be
                tried instead of being stuck retrying whatever failed. */}
            {!isEmos && step === 11 && stepState[11] !== 'done' && !running && (
              <div style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                  <Pill accent onClick={() => runStep(11, true)}>Install latest from GitHub</Pill>
                  <Pill small onClick={doCheckRelease} disabled={checkingRelease}>
                    {checkingRelease ? 'Checking…' : 'Check for newer release'}
                  </Pill>
                  {latestRelease && (
                    <span style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)' }}>
                      Latest on GitHub: {latestRelease.version}
                    </span>
                  )}
                </div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', letterSpacing: '0.04em' }}>— or —</div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--text2)', letterSpacing: '0.08em' }}>
                  {stepState[11] === 'error' ? 'SELECT A DIFFERENT BUILD (ARMv7)' : 'CUSTOM ECHOMUSE SERVER BINARY (ARMv7)'}
                </div>
                <input
                  type="file"
                  onChange={e => setBinaryFile(e.target.files[0])}
                  style={{ fontFamily: "'DM Mono',monospace", fontSize: 11 }}
                />
                {!!binaryFile && <Pill onClick={() => runStep(11, false)}>Install Custom Build</Pill>}
              </div>
            )}

            {/* emOS step 3: the EchoMuse binary, same choice the FireOS flow
                offers at its step 11. */}
            {isEmos && step === _E.install_em && stepState[step] !== 'done' && !running && (
              <div style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                  <Pill accent onClick={() => runStep(_E.install_em, true)}>Install latest from GitHub</Pill>
                  <Pill small onClick={doCheckRelease} disabled={checkingRelease}>
                    {checkingRelease ? 'Checking…' : 'Check for newer release'}
                  </Pill>
                  {latestRelease && (
                    <span style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)' }}>
                      Latest on GitHub: {latestRelease.version}
                    </span>
                  )}
                </div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', letterSpacing: '0.04em' }}>— or —</div>
                <input
                  type="file"
                  onChange={e => setBinaryFile(e.target.files[0])}
                  style={{ fontFamily: "'DM Mono',monospace", fontSize: 11 }}
                />
                {!!binaryFile && <Pill onClick={() => runStep(_E.install_em, false)}>Install Custom Build</Pill>}
              </div>
            )}

            {/* Crumpet escrow fallback: if the published controller release
                lacks the crumpet MTD/BCB helpers in init32, let the user pick
                a local static ARM32 init right at the escrow step. */}
            {isEmos && step === _E.escrow_boot
              && (provBoard === 'crumpet' || crumpetDirectRef.current)
              && stepState[step] === 'error' && !running && (
              <div style={{ marginBottom: 'var(--space-6)', display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>
                <div style={{ fontFamily: 'var(--font-mono)', fontSize: 'var(--fs-xs)', color: 'var(--text2)', letterSpacing: 'var(--tracking-label)' }}>
                  LOCAL CRUMPET-CAPABLE INIT32 BINARY (ARM32, STATIC)
                </div>
                <input
                  type="file"
                  onChange={e => setInitFile(e.target.files[0])}
                  style={{ fontFamily: 'var(--font-mono)', fontSize: 'var(--fs-md)' }}
                />
                {!!initFile && <Pill onClick={() => runStep(_E.escrow_boot)}>Retry Escrow with this init32</Pill>}
              </div>
            )}

            {/* emOS step 5: the init the image is built around. The release
                is the ordinary path; the picker is for building against a
                version that is not published yet. */}
            {isEmos && step === _E.build_emos && stepState[step] !== 'done' && !running && (
              <div style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 10 }}>
                <Pill accent onClick={() => runStep(_E.build_emos, true)}>Build with the latest emOS release</Pill>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', letterSpacing: '0.04em' }}>— or —</div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--text2)', letterSpacing: '0.08em' }}>
                  {stepState[step] === 'error' ? 'SELECT A DIFFERENT INIT' : 'YOUR OWN INIT BINARY (AARCH64, STATIC)'}
                </div>
                <input
                  type="file"
                  onChange={e => setInitFile(e.target.files[0])}
                  style={{ fontFamily: "'DM Mono',monospace", fontSize: 11 }}
                />
                {!!initFile && <Pill onClick={() => runStep(_E.build_emos, false)}>Build with this init</Pill>}
              </div>
            )}

            {/* emOS step 6: the partition write. Deliberately a button — this
                is the only irreversible-looking step in the flow, and it
                should not begin while nobody is watching. */}
            {isEmos && step === _E.flash_emos && stepState[step] !== 'done' && !running && (
              <div style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 8 }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)' }}>
                  Writes the built image to {emosTarget || 'the boot partition'}.
                  Your escrowed image restores it in about ten seconds and leaves /data alone.
                </div>
                <Pill accent onClick={() => runStep(_E.flash_emos)}>Flash emOS</Pill>
              </div>
            )}

            {/* The undo, offered where it is needed rather than printed as a dd
                command. Shown on a failed flash (6) and a failed first boot (7)
                — the second is the case that matters most, because a device
                that took the write and never came back is the one whose
                operator has nothing else to try. It needs ADB, so it is only
                useful while the device is still in TWRP; that is exactly the
                state both failures leave it in. */}
            {/* FireOS: steps 2-4, the TWRP steps after its escrow (#468). Magisk
                at step 3 rewrites the boot partition too, so the restore undoes
                both. Not offered once Android is up — no TWRP, no restore. */}
            {(isEmos ? (step === _E.flash_emos || step === _E.reboot_watch) : (step >= 2 && step <= 4))
              && stepState[step] === 'error' && !running
              // Only when there is something to put back: this session
              // escrowed an image, or it was resumed after a reload and the
              // operator may hold the download. A step that failed before
              // its escrow showed a picker for a file that did not exist.
              && (emosRef || restored) && (
              <div className="em-inset" style={{ marginBottom: 12, display: 'flex', flexDirection: 'column', gap: 8, padding: 10 }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)' }}>
                  Put {emosTarget || 'the boot partition'} back to the image escrowed at step 3
                  {emosRef ? ` (md5 ${emosRef.md5.slice(0, 8)}…)` : ''}. Verified against the
                  partition afterwards, and /data is untouched — everything installed stays.
                </div>
                {!emosRef && (
                  <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--warn)' }}>
                    This session has no escrowed image — choose the
                    {isEmos ? ' echomuse-stock-boot-*.img' : ' echomuse-boot-before-patch-*.img'} downloaded at step 3.
                  </div>
                )}
                <input type="file" accept=".img"
                  onChange={e => setRestoreFile(e.target.files[0] || null)}
                  style={{ fontFamily: "'DM Mono',monospace", fontSize: 10 }} />
                <Pill danger disabled={!adb || (!emosRef && !restoreFile)}
                  onClick={() => restoreEscrowedBoot(restoreFile)}>
                  Restore escrowed boot image
                </Pill>
              </div>
            )}

            {/* emOS steps 7 and 8: reboot into emOS and configure WiFi over
                the console. */}
            {/* The first boot is the one moment the operator has to watch,
                and the only one where the wrong reaction makes things worse.
                Told BEFORE the reboot rather than after it goes wrong: this
                asks somebody to act on their own hardware, so it keeps its
                length. The ring states are the ones in emos/README.md — the
                orbiting segment is the case that needs a human, because it
                means PID 1 never ran and nothing on the device will recover
                itself. */}
            {isEmos && step === _E.reboot_watch && stepState[step] !== 'done' && !running && (
              <div className="em-panel" style={{ marginBottom: 12, borderColor: 'var(--warn)' }}>
                <div className="em-label" style={{ marginBottom: 6 }}>What you do</div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)', lineHeight: 1.7, marginBottom: 10 }}>
                  <div>1. Click the button. The Echo reboots into emOS.</div>
                  <div>2. Pick <strong>emOS</strong> when the browser asks for a serial port. It appears once the ring starts filling.</div>
                  <div>Keep the cable in: it powers the Echo.</div>
                </div>
                <div style={{ marginBottom: 14 }}>
                  {/* After the reboot there is no ADB handle and
                      runRebootAndWatch skips it, so a second click only opens
                      the port picker, which times out if emOS is slow. */}
                  <Pill accent onClick={() => runStep(_E.reboot_watch)}>{adb ? 'Reboot and Connect Console' : 'Connect Console'}</Pill>
                </div>
                <div className="em-label" style={{ marginBottom: 6 }}>The ring</div>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)', lineHeight: 1.7 }}>
                  <div><strong>Blue arc growing</strong> — booting.</div>
                  <div><strong>Two blue segments throbbing at the bottom</strong> — booted, waiting for WiFi (next step).</div>
                  <div><strong style={{ color: 'var(--ok)' }}>Filling to the top, then white</strong> — on the network. Done.</div>
                  <div><strong style={{ color: 'var(--warn)' }}>Solid amber</strong> — restoring its last good image. Leave it.</div>
                  <div><strong style={{ color: 'var(--warn)' }}>Red, stopped</strong> — a boot stage failed. Recoverable, below.</div>
                  <div><strong style={{ color: 'var(--error)' }}>One segment orbiting a full blue ring for over a minute</strong> — emOS never started. Needs you, below.</div>
                </div>
                {/* Kept whatever it costs in length: it asks somebody to act
                    on their own hardware, and the wrong reaction (power
                    cycling) is what makes a recoverable Echo unrecoverable. */}
                <p style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, color: 'var(--text2)', lineHeight: 1.7, margin: '10px 0 0' }}>
                  <strong>Only two of those need you</strong> — <strong>red, stopped</strong>, or{' '}
                  <strong>one segment orbiting a full blue ring for more than a minute</strong>.
                  Anything else means emOS is still starting, so leave it to finish;
                  power cycling a recoverable Echo is what turns it into a
                  case-opening job. For either of the two:{' '}
                  {(provBoard === 'crumpet' || crumpetDirectRef.current)
                    ? <>power-cycle the Echo; after 7 failed starts the bootloader falls back automatically to Mode-3 FireOS on the other slot, or boot into USB RAM recovery to switch BCB back.</>
                    : <>unplug it, hold <strong>mute</strong> or <strong>+</strong> (<a href="https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/" target="_blank"
                      rel="noreferrer">which one depends on your amonet version</a>) and plug it
                      back in to reach TWRP, reconnect here and use{' '}
                      <strong>Restore escrowed boot image</strong>. About ten seconds, and /data
                      is untouched.</>}
                </p>
              </div>
            )}
            {isEmos && step === _E.wifi_register && stepState[step] !== 'done' && !running && (
              <WifiPanel
                ready={emosConsole}
                wifiSsid={wifiSsid} setWifiSsid={setWifiSsid}
                wifiPsk={wifiPsk}   setWifiPsk={setWifiPsk}
                onScan={() => scanWifiConsole(emosConsole)
                  .then(nets => setWifiNetworks(nets))
                  .catch(e => addLog(`Scan failed: ${e.message}`, 'error'))}
                networks={wifiNetworks}
                onConnect={() => { if (wifiSsid) runStep(_E.wifi_register); }}
                onSkip={() => runStep(_E.wifi_register, true)}
              />
            )}
            {/* Step 10: WiFi configuration (FireOS flow — emOS configures WiFi over the console at step 8) */}
            {!isEmos && step === 10 && stepState[10] !== 'done' && !running && (
              <WifiPanel
                ready={adb}
                wifiSsid={wifiSsid} setWifiSsid={setWifiSsid}
                wifiPsk={wifiPsk}   setWifiPsk={setWifiPsk}
                onScan={() => scanWifi(adb).then(nets => setWifiNetworks(nets)).catch(e => addLog(`Scan failed: ${e.message}`, 'error'))}
                networks={wifiNetworks}
                onConnect={() => { if (wifiSsid) runStep(10); }}
                onSkip={skipWifiIfConnected}
                onAbort={() => { markStep(10, 'error'); addLog('WiFi skipped — provision incomplete.', 'warn'); }}
              />
            )}

            {/* The only control available while a step is in flight. The
                disconnect listener handles the cable being pulled, but a step
                can stall for reasons the browser does not report — a device
                that has stopped answering while still enumerated, say — and
                without this the only way out is reloading the page, which
                loses the transcript the operator would otherwise paste into
                an issue. */}
            {running && (
              <div style={{ marginBottom: 10, display: 'flex', gap: 8 }}>
                <Pill danger onClick={() => abandonStep('Step cancelled.')}>Cancel step</Pill>
              </div>
            )}

            {/* Retry / recovery — one panel so the primary action is obvious */}
            {stepFailed && !INPUT_STEPS.has(cur.id) && (
              <div className="em-panel em-wizard-recovery">
                <div className="em-label">This step failed</div>
                {stepError && (
                  <p className="em-wizard-recovery__reason">{_stepFailureReason(stepError)}</p>
                )}
                <p className="em-wizard-recovery__hint">{recoveryHint()}</p>
                {cur.id === 'patch_boot' && needF1r30s && (
                  <input type="file" accept=".zip" aria-label="f1r30s.zip"
                    onChange={e => setF1r30sFile(e.target.files[0] || null)}
                    style={{ fontFamily: "'DM Mono',monospace", fontSize: 10, marginBottom: 10 }} />
                )}
                {/* The same warning the Detail modal's delete gives (#375).
                    The matched device is resolved out of knownDevices rather
                    than carried across, so the port is named here too — only
                    its id survives on the error. */}
                {step === 0 && duplicateDeviceId && (() => {
                  const dup = (knownDevices || []).find(d => d && d.device_id === duplicateDeviceId);
                  return (
                    <p className="em-wizard-recovery__hint" style={{ color: 'var(--warn)' }}>
                      {_deleteHaWarning(dup || { device_id: duplicateDeviceId })}
                    </p>
                  );
                })()}
                <div className="em-wizard-recovery__actions">
                  {/* Not offered where a retry cannot help: a registered Echo
                      needs one of the two choices below first. */}
                  {!(step === 0 && duplicateDeviceId) && (
                    <Pill accent
                      disabled={cur.id === 'patch_boot' && needF1r30s && !f1r30sFile}
                      onClick={() => runStep(step)}>Retry</Pill>
                  )}
                   {!CONNECT.has(step) && (
                    <Pill onClick={reconnectAdb}>{adb ? 'Reconnect' : 'Reconnect device'}</Pill>
                  )}
                  {diagnostics && (
                    <Pill small onClick={downloadDiagnostics}>Download diagnostics</Pill>
                  )}
                  {/* Offered FIRST, and not `danger`: re-provisioning to pick
                      up a newer emOS is the ordinary reason to be here, and
                      keeping the record is what makes it cheap — the device
                      keeps its port, so Home Assistant keeps its satellite. */}
                  {step === 0 && duplicateDeviceId && (
                    <Pill accent onClick={() => {
                      keepRecordRef.current = duplicateDeviceId;
                      addLog(`Keeping "${duplicateDeviceId}" on the controller: `
                           + `the device keeps its port, config and Home `
                           + `Assistant entities.`, 'ok');
                      setDuplicateDeviceId(null);
                      // Straight on: the choice was the fix, and a second
                      // click on Retry was one step nobody knew to take.
                      runStep(0);
                    }}>Re-provision, keep its record</Pill>
                  )}
                  {step === 0 && duplicateDeviceId && (
                    <Pill danger onClick={async () => {
                      try {
                        await API.del(`/api/devices/${duplicateDeviceId}`);
                        addLog(`Deleted "${duplicateDeviceId}" from controller. You can retry now.`, 'ok');
                        setDuplicateDeviceId(null);
                        markStep(0, 'pending');
                      } catch (e) {
                        addLog(`Delete failed: ${e.error || e.message || 'unknown error'} — check /api/devices/{id} DELETE exists in em_api.py.`, 'error');
                      }
                    }}>Delete "{duplicateDeviceId}" from controller</Pill>
                  )}
                </div>
              </div>
            )}

            {stepFailed && INPUT_STEPS.has(cur.id) && (
              <div className="em-panel em-wizard-recovery">
                <div className="em-label">This step failed</div>
                {stepError && (
                  <p className="em-wizard-recovery__reason">{_stepFailureReason(stepError)}</p>
                )}
                <p className="em-wizard-recovery__hint">{recoveryHint()}</p>
                <div className="em-wizard-recovery__actions">
                  <Pill onClick={reconnectAdb}>{adb ? 'Reconnect' : 'Reconnect device'}</Pill>
                  {diagnostics && (
                    <Pill small onClick={downloadDiagnostics}>Download diagnostics</Pill>
                  )}
                </div>
              </div>
            )}

            </>)}

            {/* Progress bar — accent slate, same as toggles/sliders */}
            {progress && (
              <div style={{ margin: '6px 0 10px' }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', marginBottom: 4 }}>{progress.label}</div>
                <div style={{ height: 4, background: 'var(--sunken)', borderRadius: 2 }}>
                  <div style={{ height: '100%', width: `${Math.min(100, (progress.pct || 0) * 100).toFixed(0)}%`, background: 'var(--accent)', borderRadius: 2, transition: 'width 0.2s' }}/>
                </div>
              </div>
            )}

            {/* Done message */}
            {isDone && (
              <div style={{ margin: '6px 0 10px', display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ fontFamily: "'DM Mono',monospace", fontSize: 11, color: 'var(--ok)', lineHeight: 1.7 }}>
                  Provisioning complete. The device has rebooted and will discover the controller via mDNS,
                  appearing in the dashboard as a pending device within ~30s.
                </div>
                <div><Pill accent onClick={onClose}>Done</Pill></div>
              </div>
            )}

            </div>

            {/* Log output — same console treatment as the Updates tab.
                The copy action matters more than it looks: this transcript is
                the entire record of a provision, and it is what gets pasted
                when something needs diagnosing. Selecting it by hand out of a
                scrolling box loses the top of it. */}
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', marginTop: 10 }}>
              <span style={{ fontFamily: "'DM Mono',monospace", fontSize: 9, color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: '0.15em' }}>
                Output{log.length > 0 ? ` — ${log.length} lines` : ''}
              </span>
              {log.length > 0 && (
                <Pill small onClick={() => {
                  const text = log.map(e => e.msg).join('\n');
                  navigator.clipboard.writeText(text)
                    .then(() => addLog('(transcript copied to clipboard)'))
                    .catch(() => addLog('Clipboard blocked by the browser — select the text manually.', 'warn'));
                }}>Copy log</Pill>
              )}
            </div>
            <div
              ref={logRef}
              className="em-console"
              style={{ flex: '1 0 120px', minHeight: 120, marginTop: 10 }}
            >
              {log.length === 0
                ? <span style={{ color: 'var(--lcd-dim)' }}>— no output yet —</span>
                : log.map((e, i) => (
                  <div key={i} className={_wizardLogClass(e.msg, e.type)}>
                    {e.msg}
                  </div>
                ))
              }
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// ─── App ──────────────────────────────────────────────────────────────────────

// ─── DeviceConfigForm ─────────────────────────────────────────────────────────
// Shared config form used by both the per-device config tab and the global
// settings panel. disabled=true renders all controls read-only.

// ─── DeviceDiagram ────────────────────────────────────────────────────────────
// Top-down Echo Dot diagram. 0°=top (vol+ button / cable), clockwise.
// SVG coords: x=sin(deg)*r, y=-cos(deg)*r
// MK1=330° (-45,-78), MK2=30° (45,-78), MK3=90° (90,0),
// MK4=150° (45,78),   MK5=210° (-45,78), MK6=270° (-90,0)

function DeviceDiagram({ activeMics, patternType }) {
  const MIC_POS = {
    mk1: [-45,-78], mk2: [45,-78], mk3: [90,0],
    mk4: [45,78],   mk5: [-45,78], mk6: [-90,0],
  };
  const ALL = Object.keys(MIC_POS);

  return (
    <svg width="200" height="200" viewBox="-110 -110 220 220" style={{ display:'block', overflow:'visible' }}>
      <defs>
        <radialGradient id="dcfsg" cx="35%" cy="30%" r="70%">
          <stop offset="0%" stopColor="#3a3a3a"/>
          <stop offset="40%" stopColor="#242424"/>
          <stop offset="100%" stopColor="#161616"/>
        </radialGradient>
        <radialGradient id="dcfbg" cx="35%" cy="30%" r="65%">
          <stop offset="0%" stopColor="#323232"/>
          <stop offset="100%" stopColor="#1c1c1c"/>
        </radialGradient>
        <filter id="dcfmg" x="-100%" y="-100%" width="300%" height="300%">
          <feGaussianBlur stdDeviation="3.5" result="b"/>
          <feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge>
        </filter>
        <filter id="dcfpg" x="-30%" y="-30%" width="160%" height="160%">
          <feGaussianBlur stdDeviation="5" result="b"/>
          <feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge>
        </filter>
        <clipPath id="dcfsc"><circle cx="0" cy="0" r="104"/></clipPath>
        <pattern id="dcfgr" patternUnits="userSpaceOnUse" width="5" height="5">
          <circle cx="2.5" cy="2.5" r="0.8" fill="rgba(0,0,0,0.3)"/>
        </pattern>
      </defs>

      {/* Pickup pattern — behind shell */}
      {patternType === 'omni' && <>
        <circle cx="0" cy="0" r="116" fill="rgba(64,88,120,0.07)" stroke="rgba(64,88,120,0.25)" strokeWidth="5" filter="url(#dcfpg)"/>
        <circle cx="0" cy="0" r="116" fill="none" stroke="#405878" strokeWidth="1.5" strokeDasharray="5 3"/>
      </>}
      {patternType === 'front' && <>
        <path d="M-116,0 A116,116 0 0,0 116,0 Z" fill="rgba(64,88,120,0.07)" stroke="rgba(64,88,120,0.25)" strokeWidth="5" filter="url(#dcfpg)"/>
        <path d="M-116,0 A116,116 0 0,0 116,0 Z" fill="rgba(64,88,120,0.09)" stroke="#405878" strokeWidth="1.5"/>
      </>}
      {patternType === 'rear' && <>
        <path d="M-116,0 A116,116 0 0,1 116,0 Z" fill="rgba(64,88,120,0.07)" stroke="rgba(64,88,120,0.25)" strokeWidth="5" filter="url(#dcfpg)"/>
        <path d="M-116,0 A116,116 0 0,1 116,0 Z" fill="rgba(64,88,120,0.09)" stroke="#405878" strokeWidth="1.5"/>
      </>}

      {/* Shell */}
      <circle cx="0" cy="0" r="108" fill="#0a0a0a"/>
      <circle cx="0" cy="0" r="104" fill="url(#dcfsg)"/>

      {/* LED ring */}
      <circle cx="0" cy="0" r="96" fill="none" stroke="#0d0d0d" strokeWidth="11" clipPath="url(#dcfsc)"/>
      <circle cx="0" cy="0" r="96" fill="none"
        stroke={patternType === 'omni' ? '#40906a' : '#40906a'}
        strokeWidth="7" strokeDasharray="36.3 14.0"
        transform="rotate(-90)" clipPath="url(#dcfsc)"/>
      <circle cx="0" cy="0" r="96" fill="none" stroke="#161616" strokeWidth="11"
        strokeDasharray="1.5 49" transform="rotate(-90)" clipPath="url(#dcfsc)"/>

      {/* Inner disc */}
      <circle cx="0" cy="0" r="82" fill="#1a1a1a"/>
      <circle cx="0" cy="0" r="82" fill="url(#dcfgr)" clipPath="url(#dcfsc)"/>
      <circle cx="0" cy="0" r="82" fill="none" stroke="rgba(255,255,255,0.04)" strokeWidth="1"/>

      {/* Buttons. The printed marks are the device's own grey (the login page
          draws them the same), not a theme token: --sheen is 5% white in the dark
          theme, which left them invisible there. */}
      <circle cx="0"   cy="-44" r="15" fill="url(#dcfbg)" stroke="rgba(255,255,255,0.05)" strokeWidth="0.5"/>
      <text x="0" y="-39" textAnchor="middle" fontSize="15" fill="#b0b0b0" fontFamily="sans-serif" fontWeight="300">+</text>
      <circle cx="44"  cy="0"   r="15" fill="url(#dcfbg)" stroke="rgba(255,255,255,0.05)" strokeWidth="0.5"/>
      <circle cx="44"  cy="0"   r="4.5" fill="#b0b0b0"/>
      <circle cx="0"   cy="44"  r="15" fill="url(#dcfbg)" stroke="rgba(255,255,255,0.05)" strokeWidth="0.5"/>
      <text x="0" y="50" textAnchor="middle" fontSize="15" fill="#b0b0b0" fontFamily="sans-serif" fontWeight="300">−</text>
      <circle cx="-44" cy="0"   r="15" fill="url(#dcfbg)" stroke="rgba(255,255,255,0.05)" strokeWidth="0.5"/>
      <g transform="translate(-44,0)">
        <rect x="-3.5" y="-7.5" width="7" height="10" rx="3.5" fill="#b0b0b0"/>
        <path d="M-6,1.5 Q-6,8 0,8 Q6,8 6,1.5" fill="none" stroke="#b0b0b0" strokeWidth="1.5" strokeLinecap="round"/>
        <line x1="0" y1="8" x2="0" y2="11" stroke="#b0b0b0" strokeWidth="1.5" strokeLinecap="round"/>
      </g>

      {/* Centre mic */}
      <circle cx="0" cy="0" r="2.5" fill="rgba(255,255,255,0.18)"/>

      {/* Perimeter mics */}
      {ALL.map(id => {
        const [cx, cy] = MIC_POS[id];
        const active = activeMics.includes(id);
        return (
          <g key={id}>
            <circle cx={cx} cy={cy} r="6"
              fill={active ? '#1a3a5a' : '#1e2020'}
              filter={active ? 'url(#dcfmg)' : undefined}/>
            <circle cx={cx} cy={cy} r="4" fill={active ? '#4a7ab8' : '#2a2a2a'}/>
          </g>
        );
      })}

      <ellipse cx="-14" cy="-20" rx="22" ry="13" fill="rgba(255,255,255,0.04)"/>
    </svg>
  );
}

// Mini version for preset cards
function DeviceDiagramMini({ activeMics, patternType }) {
  const MIC_POS = {
    mk1: [-45,-78], mk2: [45,-78], mk3: [90,0],
    mk4: [45,78],   mk5: [-45,78], mk6: [-90,0],
  };
  return (
    <svg width="52" height="52" viewBox="-110 -110 220 220">
      <circle cx="0" cy="0" r="108" fill="#0a0a0a"/>
      <circle cx="0" cy="0" r="104" fill="#222"/>
      <circle cx="0" cy="0" r="96" fill="none" stroke="#0d0d0d" strokeWidth="11"/>
      <circle cx="0" cy="0" r="96" fill="none"
        stroke={patternType === 'omni' ? '#40906a' : '#40906a'}
        strokeWidth="7" strokeDasharray="36.3 14" transform="rotate(-90)"/>
      <circle cx="0" cy="0" r="96" fill="none" stroke="#161616" strokeWidth="11"
        strokeDasharray="1.5 49" transform="rotate(-90)"/>
      <circle cx="0" cy="0" r="82" fill="#1a1a1a"/>
      {patternType === 'omni' && <circle cx="0" cy="0" r="68" fill="rgba(64,88,120,0.18)" stroke="#405878" strokeWidth="2"/>}
      {patternType === 'front' && <path d="M-68,0 A68,68 0 0,0 68,0 Z" fill="rgba(64,88,120,0.18)" stroke="#405878" strokeWidth="2"/>}
      {patternType === 'rear'  && <path d="M-68,0 A68,68 0 0,1 68,0 Z" fill="rgba(64,88,120,0.18)" stroke="#405878" strokeWidth="2"/>}
      {Object.entries(MIC_POS).map(([id,[cx,cy]]) => (
        <circle key={id} cx={cx} cy={cy} r="4"
          fill={activeMics.includes(id) ? '#4a7ab8' : '#2a2a2a'}/>
      ))}
    </svg>
  );
}


// ─── DeviceConfigForm ─────────────────────────────────────────────────────────
// The config rendered as the actual signal path: numbered stages from the
// microphones to the speaker, each labelled with WHERE it runs (device /
// controller) and WHAT it affects (wake stream / button turns / playback).
// Stage-specific advanced controls live inside their stage's disclosure, so
// "tucked away" never means "unclear what it belongs to".
// disabled=true = read-only (used when device is on global config).

// ScopeChip — small badge saying where a stage runs / what it affects.
function ScopeChip({ children, tone }) {
  const colors = {
    device:     { bg: 'rgba(40,96,64,0.12)',  border: 'rgba(40,96,64,0.35)',  text: 'var(--ok)' },
    controller: { bg: 'rgba(64,88,120,0.12)', border: 'rgba(64,88,120,0.35)', text: 'var(--accent)' },
    scope:      { bg: 'var(--hairline)',     border: 'rgba(0,0,0,0.15)',     text: 'var(--text2)' },
  }[tone || 'scope'];
  return (
    <span style={{
      fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xs)', textTransform: 'uppercase',
      letterSpacing: 'var(--tracking-label)', padding: 'var(--space-2) var(--space-4)', borderRadius: 'var(--radius-sm)',
      background: colors.bg, border: `1px solid ${colors.border}`, color: colors.text,
      whiteSpace: 'nowrap',
    }}>{children}</span>
  );
}

// EqSliders — one vertical fader per band, ±12 dB. Live-updates eqBands so
// the curve above redraws as you drag.
function EqSliders({ bands, onChange, disabled }) {
  const FREQ_LABELS = ['125', '250', '500', '1k', '2k', '3.5k', '5.5k', '8k'];
  return (
    // Eight equal columns and no gap, so each fader sits under its band's
    // centre on EqCurve, which uses the same columns.
    <div style={{ display: 'flex', ...(disabled ? { opacity: 0.45, pointerEvents: 'none' } : {}) }}>
      {bands.map((g, i) => (
        <div key={i} style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', flex: 1, minWidth: 0 }}>
          <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xs)', color: g !== 0 ? 'var(--accent)' : 'var(--muted)', marginBottom: 'var(--space-1)', fontWeight: g !== 0 ? 600 : 400 }}>
            {(g > 0 ? '+' : '') + g}
          </div>
          {/* Native vertical slider via writing-mode — a rotate() transform
              renders fine but breaks drag gestures (pointer capture math
              stays in the untransformed axis, so only clicks land).
              orient="vertical" covers older Firefox. */}
          <input type="range" min={-12} max={12} step={1} value={g} orient="vertical"
            aria-label={`EQ ${FREQ_LABELS[i]} Hz`}
            onChange={e => { const nb = [...bands]; nb[i] = Number(e.target.value); onChange(nb); }}
            style={{ writingMode: 'vertical-lr', direction: 'rtl', WebkitAppearance: 'slider-vertical', width: 20, height: 76, cursor: 'pointer' }}/>
          <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xs)', color: 'var(--muted)', marginTop: 'var(--space-1)' }}>{FREQ_LABELS[i]}</div>
        </div>
      ))}
    </div>
  );
}

// Stage / StageAdvanced — module-scope so React preserves component
// identity across DeviceConfigForm renders (inner definitions would remount
// the subtree every render, breaking slider drags mid-gesture).
const STAGE_MONO = "var(--font-mono)";

// Mirror of em_config_sections.SECTIONS — which config keys each stage owns,
// so a stage can be scoped to the fleet or to this device independently.
//
// Python is canonical. This literal is deliberately plain JSON (no comments,
// no trailing commas, double quotes) because tests/test_config_sections.py
// parses it straight out of this file and fails if the two ever drift — a
// control sitting under a toggle that does not govern it would look fine and
// be silently wrong.
const CONFIG_SECTIONS = {
  "playback": ["eqBands", "eqLoudness", "duckDb", "responseLevel", "limiterEnabled", "limiterThreshold", "limiterRelease", "bassGuardEnabled", "bassGuardDb", "streamReply", "volumeButtonSound"],
  "wakeword": ["owwModel", "owwThreshold", "owwModel2", "owwThreshold2", "owwSpeexNs", "bargeInEnabled", "bargeInThreshold", "wakeArbitrationMs", "owwOnDevice", "wakeSound", "wakeSoundLevel", "wakeClipCapture", "wakeClipMinScore", "wakeClipKeep"],
  "microphones": ["adcMicpga", "adcDigitalGain", "micGainDb", "beamformingEnabled", "beamAngle", "wakeMic", "aecEnabled", "aecDelayMs", "aecTailMs", "aecRefSource", "nsAsr", "saveUtterances"],
  "ring": ["ledScene", "ledListenColor", "ledThinkColor", "ledFestive", "remoteVolumeArc", "meterAttack", "meterDecay", "meterFloor", "meterGamma", "meterRef", "meterCurve"],
  "advanced": ["agcEnabled", "vadThreshold", "vadSpeechMs", "vadSilenceMs", "buttonSingleTapEvent", "buttonMultiTapMs", "consolePassword", "consoleTimeoutMin", "controllerEndpoints"],
  "bluetooth": ["bleProxyEnabled", "bleProxyConnections"],
  "sendspin": ["sendspinEnabled", "sendspinUnpaired"]
};

// Display labels for the section ids, and the reverse key -> section index
// that lets a write be gated by the section owning the key it touches.
const SECTION_LABELS = {
  playback: 'Playback', wakeword: 'Wake word', microphones: 'Microphones',
  ring: 'Ring', advanced: 'Advanced', bluetooth: 'Bluetooth', sendspin: 'Sendspin',
};
const KEY_SECTION = {};
Object.entries(CONFIG_SECTIONS).forEach(([sid, keys]) => {
  keys.forEach(k => { KEY_SECTION[k] = sid; });
});
// Mirror of em_config_sections.STATE_KEYS — always the device's own,
// never fleet-inherited, whatever the section scoping says.
const STATE_KEYS = ['startupVolume'];
// Mirror of em_config_sections.DEVICE_KEY_DEFAULTS — one Echo's own, never
// the fleet's: off unless set on that Echo.
const DEVICE_KEY_DEFAULTS = { sshEnabled: false, sshAuthorizedKeys: '' };

// Effective config = fleet, with the device's own values layered over it for
// the sections it overrides. This must FILTER rather than blind-merge
// device.config: a row migrated from the pre-v8 boolean still carries values
// for every section, so a plain merge shows a device's stale settings while
// every stage claims to be following the fleet (observed on Office, which
// displayed hey_rhasspy/standard while actually running hey_mycroft/malevolent).
function effectiveConfig(globalConfig, device) {
  const secs = device.config_sections ?? [];
  const own  = device.config || {};
  const out  = { ...(globalConfig || {}) };
  Object.keys(own).forEach(k => {
    const sec = KEY_SECTION[k];
    if ((sec && secs.includes(sec)) || STATE_KEYS.includes(k)) out[k] = own[k];
  });
  Object.entries(DEVICE_KEY_DEFAULTS).forEach(([k, d]) => { out[k] = own[k] ?? d; });
  return out;
}

// Which approved Echoes keep their own settings for each section:
// { sectionId: [label, ...] }. A fleet save never reaches an Echo for a
// section it overrides, and the fleet page used to give no sign of it.
function fleetOverrides(devices) {
  const out = {};
  (devices || []).forEach(d => {
    if (!d || !d.approved) return;
    (d.config_sections || []).forEach(sid => {
      if (!CONFIG_SECTIONS[sid]) return;
      (out[sid] = out[sid] || []).push(d.label || d.device_id);
    });
  });
  Object.values(out).forEach(names => names.sort((a, b) => a.localeCompare(b)));
  return out;
}

// Who, in a few words: one or two names, then a count, so a fleet where
// many Echoes keep their own settings never turns into a list.
function echoesPhrase(names) {
  if (!names || !names.length) return '';
  if (names.length === 1) return names[0];
  if (names.length === 2) return `${names[0]} and ${names[1]}`;
  return `${names.length} Echoes`;
}

// One clause naming who a fleet change in a section does not reach.
function overrideText(names) {
  if (!names || !names.length) return '';
  return `${echoesPhrase(names)} ${names.length === 1 ? 'has its' : 'have their'} own settings`;
}

// After a fleet save: the Echoes left unchanged, for the sections the save
// actually changed. [] when every changed section reached everyone.
function skippedBySave(before, after, overrides) {
  const changed = new Set();
  Object.keys({ ...(before || {}), ...(after || {}) }).forEach(k => {
    const sid = KEY_SECTION[k];
    if (sid && JSON.stringify((before || {})[k]) !== JSON.stringify((after || {})[k])) changed.add(sid);
  });
  const names = new Set();
  changed.forEach(sid => (overrides[sid] || []).forEach(n => names.add(n)));
  return [...names].sort((a, b) => a.localeCompare(b));
}

// ScopeToggle — per-stage Fleet/Device switch. Shown only on a device's
// config (the fleet view has nothing to inherit from).
// The two states are filled SOLID rather than tinted. At the 0.12-0.16 alpha
// the rest of the page uses, this sat beside the ScopeChips in the same
// colours and read as another chip — a label, not something you could press.
// Solid fill plus a "SCOPE" caption makes it legible as a control and makes
// the current state obvious across a scrolling page.
const SCOPE_FLEET  = 'var(--accent)';  // same blue as the "controller" ScopeChip
const SCOPE_DEVICE = 'var(--ok)';  // same green as the "device" ScopeChip

function ScopeToggle({ local, onChange, disabled }) {
  const btn = (active, label, next, title) => (
    <button
      type="button"
      title={title}
      disabled={disabled}
      onClick={() => !disabled && onChange(next)}
      style={{
        fontFamily: STAGE_MONO, fontSize: 'var(--fs-xs)', letterSpacing: 'var(--tracking-label)',
        textTransform: 'uppercase', padding: 'var(--space-2) var(--space-5)', border: 'none',
        cursor: disabled ? 'default' : 'pointer',
        background: active ? (next ? SCOPE_DEVICE : SCOPE_FLEET) : 'transparent',
        color: active ? 'var(--raised)' : 'var(--muted)',
        fontWeight: active ? 600 : 400,
        transition: 'background 0.15s, color 0.15s',
      }}>{label}</button>
  );
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 'var(--space-4)', opacity: disabled ? 0.5 : 1 }}>
      <span style={{
        fontFamily: STAGE_MONO, fontSize: 'var(--fs-2xs)', letterSpacing: 'var(--tracking-label)',
        textTransform: 'uppercase', color: 'var(--muted)',
      }}>Scope</span>
      <span style={{
        display: 'inline-flex', borderRadius: 'var(--radius-md)', overflow: 'hidden',
        border: `1px solid ${local ? SCOPE_DEVICE : SCOPE_FLEET}`,
        background: 'var(--hairline)',
      }}>
        {btn(!local, 'Fleet', false, 'This section follows the fleet-wide setting')}
        {btn(local, 'Device', true, 'Override this section for this device only')}
      </span>
    </span>
  );
}

function Stage({ n, title, chips, desc, children, scope, dim, after }) {
  return (
    <Panel>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 'var(--space-6)', marginBottom: 'var(--space-3)', flexWrap: 'wrap' }}>
        <div style={{ display: 'flex', alignItems: 'baseline', gap: 'var(--space-5)' }}>
          <span style={{ fontFamily: STAGE_MONO, fontSize: 'var(--fs-sm)', color: 'var(--muted)' }}>{n}</span>
          <span style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-lg)', fontWeight: 600, color: 'var(--text)' }}>{title}</span>
        </div>
        <div style={{ display: 'flex', gap: 'var(--space-3)', alignItems: 'center' }}>{chips}{scope}</div>
      </div>
      <div style={{ fontFamily: STAGE_MONO, fontSize: 'var(--fs-sm)', color: 'var(--muted)', lineHeight: 1.6, marginBottom: 'var(--space-7)' }}>{desc}</div>
      {/* dim: a section following the fleet is shown read-only rather than
          hidden, so you can still see what it is inheriting. */}
      <div style={dim}>{children}</div>
      {/* after: per-device actions that are not config, so a fleet scope
          that makes the section read-only must not lock them out. */}
      {after}
    </Panel>
  );
}

function StageAdvanced({ open, onToggle, disabledStyle, children }) {
  return (
    <div style={{ marginTop: 'var(--space-7)', borderTop: '1px solid var(--hairline)', paddingTop: 'var(--space-5)' }}>
      {/* A button, so the keyboard and assistive tech can open it too. */}
      <button type="button" onClick={onToggle} aria-expanded={!!open} style={{
        fontFamily: STAGE_MONO, fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase',
        letterSpacing: 'var(--tracking-heading)', cursor: 'pointer', userSelect: 'none',
        display: 'flex', alignItems: 'center', gap: 'var(--space-3)',
        background: 'none', border: 'none', padding: 0,
      }}>
        <span aria-hidden="true">{open ? '▾' : '▸'}</span> Advanced
      </button>
      {open && <div style={{ marginTop: 'var(--space-7)', ...disabledStyle }}>{children}</div>}
    </div>
  );
}

// Mirrors em_shadow.normalise_mode: an unrecognised stored value renders as
// "Controller" rather than leaving every segment unselected, which would look
// like a control that had lost its value.
function onDeviceMode(config) {
  const v = String(config.owwOnDevice ?? 'off').toLowerCase();
  return ['off', 'shadow', 'on'].includes(v) ? v : 'off';
}

// What an Echo is actually doing with its microphone, from its own report
// (em_listen.resolve via /api/devices `listen`). One line, and it never says
// private unless the Echo said so: `streams === null` is "not known yet".
function listenStatusText(listen) {
  switch (listen.state) {
    case 'local':      return 'Now: listening privately — nothing leaves this Echo until it hears the wake word';
    case 'degraded':   return `Now: button only — ${listen.reason}`;
    case 'controller': return 'Now: streaming continuously to the controller';
    case 'diagnostic': return 'Now: streaming continuously (diagnostic)';
    case 'legacy':     return `Now: streaming continuously — ${listen.reason}`;
    default:           return listen.streams ? `Now: streaming — ${listen.reason}` : `Now: ${listen.reason || 'not reported yet'}`;
  }
}

// The fleet line: shown only when a connected Echo streams all the time, or
// has not said whether it does — never a line announcing that none do (Wil,
// 2026-09-27: too verbose). Counts only what Echoes have reported, so an
// unknown is never folded into private.
function listenFleetText(devices) {
  const live = devices.filter(d => d.connected && d.listen);
  const streaming = live.filter(d => d.listen.streams === true).length;
  const unknown = live.filter(d => d.listen.streams === null).length;
  const parts = [];
  if (streaming) parts.push(`${streaming} of ${live.length} Echo${live.length === 1 ? '' : 'es'} stream${streaming === 1 ? 's' : ''} all the time`);
  if (unknown) parts.push(`${unknown} not reported yet`);
  return parts.length ? parts.join(' · ') : null;
}

function DeviceConfigForm({ config, onChange, disabled, sections, onScopeChange,
                            shadowCapable = true, mixCapable = true,
                            holdCapable = true, triggerCapable = true,
                            localCapable = true, listen = null,
                            hwEchoRef = false, hwRefCapable = true,
                            emosFleet = true, wakeCueCapable = true,
                            wakeWord2Capable = true,
                            volumeCueCapable = true,
                            remoteVolumeArcCapable = true,
                            responseLevelCapable = true,
                            stockSoundCapable = false,
                            wakeMicCapable = true,
                            sendspinCapable = true, sendspinPanel = null,
                            bleConnectCapable = true, blePanel = null,
                            sshPanel = null, overrides = null }) {
  // emosFleet defaults TRUE for the same reason the capability props above do,
  // and for one more: it gates the console password, which is emOS-only, and
  // disabling a setting because we do not KNOW the fleet has an emOS device
  // would hide it exactly while someone sets up their first one. False is
  // passed only when every device has positively reported Android.
  // hwEchoRef defaults FALSE while its neighbours default TRUE, because it
  // is the only one that DISABLES a control rather than enabling one. The
  // fleet view has no single device to ask, so it keeps the AEC delay
  // slider live — which is right either way: the value is still pushed, and
  // still used by any device that falls back to the software tap.
  // shadowCapable defaults TRUE because this form is also the fleet-config
  // view, where there is no single device whose capability could gate a
  // control. Referencing a `device` here is what blank-screened the Config
  // tab: the prop does not exist, so `device.connected` threw during render.
  // sections == null means the fleet-config view: nothing to inherit from, so
  // no per-section switches and every control is live.
  const scoped = Array.isArray(sections);
  const isLocal = id => !scoped || sections.includes(id);

  // Writes are gated by the OWNING SECTION rather than per control. Deriving
  // the section from the key means every existing and future control becomes
  // read-only automatically when its section follows the fleet — there is no
  // per-input plumbing to forget.
  const set = (k, v) => {
    if (disabled) return;
    if (scoped && !isLocal(KEY_SECTION[k])) return;
    onChange(k, v);
  };

  // Per-stage props: the Fleet/Device switch, and the dimming for a stage
  // that is currently inheriting.
  // On the fleet page the slot says which Echoes a change here will not
  // reach, because they keep their own settings for this section.
  const scopeEl = id => scoped
    ? <ScopeToggle local={isLocal(id)} disabled={disabled}
        onChange={local => onScopeChange && onScopeChange(id, local)}/>
    : overrides?.[id]?.length
      ? <span title={`Not changed by the fleet: ${overrides[id].slice(0, 8).join(', ')}${overrides[id].length > 8 ? ` and ${overrides[id].length - 8} more` : ''}`}
          style={{ fontFamily: STAGE_MONO, fontSize: 'var(--fs-2xs)', letterSpacing: 'var(--tracking-label)',
                   color: 'var(--muted)' }}>{overrideText(overrides[id])}</span>
      : null;
  const secStyle = id => (disabled || !isLocal(id))
    ? { opacity: 0.45, pointerEvents: 'none' }
    : {};

  // Derive current mic preset from beamAngle
  const angle = config.beamAngle ?? -1;
  const currentPreset = angle === -1 ? 'omni' : (angle === 90 ? 'front' : angle === 270 ? 'rear' : 'omni');

  const PRESETS = {
    // omni = centre mic (ch6) for everything, beamforming genuinely off.
    // beamformingEnabled:true with beamAngle -1 is AUTO mode (onset-ratio
    // perimeter mic selection at turn start), which is not what this
    // preset's label or polar plot promise.
    omni:  { beamAngle: -1,  beamformingEnabled: false, activeMics: ['mk1','mk2','mk3','mk4','mk5','mk6'], patternType: 'omni'  },
    front: { beamAngle: 90,  beamformingEnabled: true,  activeMics: ['mk3','mk4','mk5','mk6'],             patternType: 'front' },
    rear:  { beamAngle: 270, beamformingEnabled: true,  activeMics: ['mk1','mk2','mk3','mk6'],             patternType: 'rear'  },
  };

  function selectPreset(key) {
    if (disabled) return;
    const p = PRESETS[key];
    onChange('beamAngle', p.beamAngle);
    onChange('beamformingEnabled', p.beamformingEnabled);
  }

  const WW_MODELS = [
    { value: 'hey_jarvis_v0.1',   label: 'Hey Jarvis'   },
    { value: 'alexa_v0.1',        label: 'Alexa'         },
    { value: 'hey_mycroft_v0.1',  label: 'Hey Mycroft'   },
    { value: 'hey_rhasspy_v0.1',  label: 'Hey Rhasspy'   },
  ];

  // Custom models discovered in the controller's data volume (oww_forge
  // output). Tile value = absolute file path — openwakeword accepts paths
  // in place of stock names, so no other plumbing is needed.
  const [customModels, loadCustomModels] = useWakeModels();
  const wwFileRef = useRef(null);

  async function uploadWakeModel(file) {
    if (!file) return;
    try {
      const resp = await API.upload('/api/oww_models/upload', file, 'model');
      await loadCustomModels();
      if (resp.model?.path) set('owwModel', resp.model.path);
    } catch (e) { alert(e.error || 'Model upload failed'); }
  }

  async function deleteWakeModel(m) {
    if (!confirm(`Delete wake model "${m.name}"?`)) return;
    try {
      await API.del(`/api/oww_models/${encodeURIComponent(m.file)}`);
      await loadCustomModels();
    } catch (e) { alert(e.error || 'Delete failed'); }
  }

  // A selected custom model that no longer exists on disk (or a bare-metal
  // path from before a Docker move) still needs a visible, selected tile.
  const orphanModel = (config.owwModel || '').endsWith('.onnx')
    && !customModels.some(m => m.path === config.owwModel)
    ? { name: wwModelLabel(config.owwModel), file: config.owwModel.split('/').pop(), path: config.owwModel, missing: true }
    : null;

  // Sensitivity runs Precise -> Eager left to right, which is the reverse of
  // the threshold it sets, so the track carries the threshold reflected about
  // the midpoint of its range. reflectT is its own inverse — the same call
  // converts both ways.
  //
  // The precise end stops at 0.975, not 1.0. openwakeword's score is a sigmoid
  // that saturates below 1.0 and both scorers test `score >= threshold`
  // (em_controller.py's ctrl_hit, and shadow.go's crossed on-device), so a
  // threshold of 1.0 is a bar nothing can clear: the most precise notch used to
  // be a setting that could never wake. 18,021 scored frames across three Gen 2
  // Dots peaked at 0.999, with 178 at or above 0.98 — so 0.975 is strict but
  // reachable.
  //
  // 0.025 per step rather than 0.1, because the precision/recall tradeoff lives
  // in the range above 0.9 and 0.1 steps jumped straight over it.
  const WAKE_T_MIN = 0.1, WAKE_T_MAX = 0.975, WAKE_T_STEP = 0.025;
  const reflectT = t => Number((WAKE_T_MIN + WAKE_T_MAX - t).toFixed(3));

  // A threshold stored before this range existed sits off the track: the old
  // slider could write exactly 1.0, and a range input clamps an out-of-range
  // value to min WITHOUT saying so, which would park the handle at the precise
  // end and read back 0.975 — a plausible number for a device that cannot wake
  // at all. Pin the handle deliberately, and keep the readout on the STORED
  // value so the number stays true until a drag writes one on the track.
  const wakeTrackFor = t => Math.min(WAKE_T_MAX, Math.max(WAKE_T_MIN, reflectT(t)));

  // Barge threshold runs the same way, Precise -> Eager, so every threshold
  // slider on this form reads alike (Wil, 2026-09-19). Same reflection; the
  // readout shows the stored value, and the handle is pinned for a value
  // stored off this track.
  const BARGE_T_MIN = 0.05, BARGE_T_MAX = 0.9, BARGE_T_STEP = 0.05;
  const reflectBarge = t => Number((BARGE_T_MIN + BARGE_T_MAX - t).toFixed(3));
  const bargeT = config.bargeInThreshold ?? 0.25;
  const bargeTrack = Math.min(BARGE_T_MAX, Math.max(BARGE_T_MIN, reflectBarge(bargeT)));
  const bar = wakeBar(config, customModels);
  const wakeT = bar.value;
  // Second wake word (#112). HA is told about the first only (its selects
  // cannot follow a second), so this is the one place it is chosen; it goes
  // to the same assistant. Firmware without wake_word_2 cannot score it on
  // the Echo; scored on the controller it works anywhere.
  const word2Ok = wakeWord2Capable || onDeviceMode(config) === 'off';
  const bar2 = wakeBar(config, customModels, 1);

  // A tile takes slot 1 when clicked; its "2" badge takes slot 2 (#112).
  // Slot 2's badge is hidden where this Echo cannot hear a second word.
  const takeSlot = (value, slot) => {
    const patch = assignWakeSlot(config, value, slot);
    if (patch) Object.entries(patch).forEach(([k, v]) => set(k, v));
  };
  const wakeTile = ({ value, label, sub, subTitle, missing, onDelete }) => {
    const slot = config.owwModel === value ? 1 : (word2Ok && config.owwModel2 && config.owwModel2 === value ? 2 : 0);
    const can1 = assignWakeSlot(config, value, 1) !== null;
    const can2 = assignWakeSlot(config, value, 2) !== null;
    const same = 'says the same as the other wake word';
    const badge = (n, can, title) => (
      <div {...asButton(e => { e.stopPropagation(); if (can) takeSlot(value, n); },
                        { pressed: slot === n, disabled: disabled || !can })}
        title={can ? title : same} aria-label={title}
        style={{ width: 20, height: 20, borderRadius: 'var(--radius-xl)', display: 'grid', placeItems: 'center',
          fontFamily: mono, fontSize: 'var(--fs-2xs)', fontWeight: 700,
          border: `1px solid ${slot === n ? 'var(--accent)' : 'var(--border-hard)'}`,
          background: slot === n ? 'var(--accent)' : 'transparent',
          color: slot === n ? 'var(--bg)' : 'var(--muted)',
          opacity: can ? 1 : 0.35, cursor: disabled || !can ? 'default' : 'pointer' }}>{n}</div>
    );
    return (
      <div key={value} {...asButton(() => { if (can1) takeSlot(value, 1); }, { pressed: slot === 1, disabled: disabled || !can1 })}
        title={can1 ? undefined : same} style={{
        background: slot
          ? 'linear-gradient(160deg,var(--accent-tint),var(--accent-line))'
          : 'linear-gradient(160deg,var(--raised),var(--surface))',
        border: `1px solid ${slot ? 'var(--accent)' : 'var(--border-soft)'}`,
        borderRadius: 'var(--radius-lg)', padding: 'var(--space-4) 52px var(--space-4) var(--space-5)', position: 'relative', minWidth: 0,
        cursor: disabled || !can1 ? 'default' : 'pointer',
        transition: 'border-color 0.15s, background 0.15s',
      }}>
        <div title={label} style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600, color: 'var(--text)', ..._ROW_TEXT, display: 'block' }}>{label}</div>
        <div title={subTitle || sub} style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: missing ? 'var(--error)' : 'var(--text2)', marginTop: 'var(--space-1)', ..._ROW_TEXT, display: 'block' }}>{sub}</div>
        <div style={{ position: 'absolute', top: 6, right: 6, display: 'flex', gap: 'var(--space-1)' }}>
          {badge(1, can1, 'Wake word')}
          {word2Ok && badge(2, can2, slot === 2 ? 'Remove as second wake word' : 'Second wake word')}
        </div>
        {!disabled && onDelete && !slot && (
          <div {...asButton(e => { e.stopPropagation(); onDelete(); })}
            title="Delete model" aria-label="Delete model"
            style={{ position: 'absolute', bottom: 4, right: 9, fontFamily: mono, fontSize: 'var(--fs-md)',
              color: 'var(--muted)', cursor: 'pointer' }}>×</div>
        )}
      </div>
    );
  };

  const bands = config.eqBands ?? [0,0,0,0,0,0,0,0];
  const RING_SCENES = [
    { value: 'standard',   label: 'Standard',   swatches: ['#00b400'] },
    { value: 'airy',       label: 'Airy',       swatches: ['#5096c8', '#96cdff'] },
    { value: 'malevolent', label: 'Malevolent', swatches: ['#6e002d', '#d22d00'] },
    { value: 'pride',      label: 'Pride',      swatches: ['#bf0000', '#bf7700', '#a9bf00', '#00bf2c', '#0055bf', '#8b00bf'] },
    { value: 'custom',     label: 'Custom',     swatches: null },
  ];
  // Relative to the device's own voicing (#229). Firmware with the stock-sound
  // profile corrects the driver itself, so Flat is the voicing picked by ear
  // (the C/E midpoint, 2026-10-18) and these faders only lean it one way. The
  // old Speech/Music presets were partial driver corrections and would stack
  // on it; v32 resets them to Flat.
  //
  // Warm and Clear are the two voicings either side of Flat, C and E, fitted
  // to these bands relative to it (within 1dB RMS, 3dB worst, 120Hz-8kHz).
  // Bands are [125 shelf, 250, 500, 1000, 2000, 3500, 5500, 8000 shelf].
  // 125 stays 0: it is a shelf, so a lift there goes straight into the bass
  // guard, which removes it.
  const EQ_PRESETS = [
    // The bypass, and the reference for any A/B. Keep it exactly zero.
    ['Flat',  [0,  0,  0, 0,  0,  0, 0,  0]],
    ['Warm',  [0,  4,  0, 0, -3, -1, 2, -6]],
    ['Clear', [0, -2, -3, 1,  4, -1, 0,  4]],
  ];
  const activeEqPreset = (EQ_PRESETS.find(([, vals]) => JSON.stringify(vals) === JSON.stringify(bands)) || [null])[0];

  const [advMics, setAdvMics] = useState(false);
  const [advRing, setAdvRing] = useState(false);
  const [advPlay, setAdvPlay] = useState(false);

  const inputStyle = disabled ? { opacity: 0.45, pointerEvents: 'none' } : {};
  const mono = "var(--font-mono)";

  // Small header for subsections inside the combined Advanced stage.
  const subHeader = (text, first) => (
    <div style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase',
      letterSpacing: 'var(--tracking-heading)', marginTop: first ? 0 : 18, marginBottom: 'var(--space-5)' }}>{text}</div>
  );

  // Ordered by how often each section gets touched: playback and wake word
  // are everyday knobs, mic capture is set-and-forget, and the button-turn
  // internals live in one Advanced bucket at the end. (Stages used to be
  // ordered by signal flow with ▼ connectors — dropped when the order
  // switched to relevance.)
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>

      {/* 01 PLAYBACK */}
      <Stage n="01" title="Playback"
        chips={<><ScopeChip tone="controller">Controller</ScopeChip><ScopeChip tone="device">Speaker</ScopeChip></>}
        desc="Response audio: Home Assistant TTS → parametric EQ → resample → device speaker. Presets set the faders; drag any fader for a custom curve."
        scope={scopeEl('playback')} dim={secStyle('playback')}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1.4fr 1fr', gap: 'var(--space-14)', alignItems: 'start' }}>
          <div>
            <EqCurve bands={bands}/>
            <EqSliders bands={bands} onChange={nb => set('eqBands', nb)} disabled={disabled}/>
            <div style={{ display: 'flex', gap: 'var(--space-3)', marginTop: 'var(--space-6)', alignItems: 'center', ...inputStyle }}>
              {EQ_PRESETS.map(([label, vals]) => (
                <Pill key={label} small accent={activeEqPreset === label} onClick={() => set('eqBands', vals)}>{label}</Pill>
              ))}
              {!activeEqPreset && (
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--accent)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-label)' }}>· Custom</span>
              )}
            </div>
          </div>
          <div>
            <div style={inputStyle}>
              <Toggle label="Speak while the reply is written"
                sub="faster with a quick model; a slow one may pause"
                value={config.streamReply ?? false} onChange={v => set('streamReply', v)}/>
            </div>
            <div style={{ marginTop: 'var(--space-4)', ...inputStyle }}>
              <Select label="Response level"
                sub={responseLevelCapable
                  ? "voice responses relative to device volume; boost tapers near maximum"
                  : "needs newer firmware on this Echo"}
                disabled={!responseLevelCapable}
                value={config.responseLevel ?? 'low'}
                options={[
                  { value: 'low', label: 'Low (normal)' },
                  { value: 'medium', label: 'Medium (+6 dB)' },
                  { value: 'high', label: 'High (+12 dB)' },
                ]}
                onChange={v => set('responseLevel', v)}/>
            </div>
            {/* Speaker protection: ONE toggle for the bass guard, and the
                limiter is not offered at all.

                These were four controls until 2026-08-20, and none of them
                can be judged by ear. The guard and the limiter cancel each
                other's most obvious cue — guard on/off is 7.7dB of overall
                level at a flat EQ and 0.2dB with the bands boosted, because
                the limiter gives back exactly what the guard takes. The depth
                moves the overall level 0.14dB across its ENTIRE range. And
                the guard mostly removes content this driver cannot radiate,
                so what remains is a second-order cleanliness gain.

                Four controls whose individual effects range from "large" to
                "nothing" depending on where the other three sit is not a
                tuning surface; it is a way to conclude the feature is broken,
                which is what happened. The limiter in particular must stay on
                — it is what stops the EQ hard-clipping what it boosts (#231),
                and that is not a preference. Every key still exists and is
                settable through the API. */}
            <div style={inputStyle}>
              <Slider label="Duck depth" disabled={!mixCapable}
                sub={mixCapable
                  ? "how far music drops under a voice response — it keeps playing instead of pausing"
                  : "needs firmware that mixes music and voice (v2.10.0+)"}
                value={config.duckDb ?? -18} min={-40} max={0} step={1} unit="dB"
                onChange={v => set('duckDb', v)}/>
            </div>
            {/* The startup-volume slider used to live here and was removed
                (2026-07-25): volume is persisted device STATE, not a setting.
                The controller writes it from every volume_state report and
                the device only re-applies it on the first config push per
                run — so moving this slider did nothing until the device
                restarted, and any real volume change overwrote it. Current
                volume is now shown read-only on the Status tab. */}
            <div style={{ marginTop: 'var(--space-4)', fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', lineHeight: 1.6 }}>
              Volume is remembered per device and restored after a reboot.
              Change it from Home Assistant or the device buttons; the current
              level is shown on the Status tab.
            </div>
            <div style={{ marginTop: 'var(--space-4)', ...inputStyle }}>
              <Toggle label="Volume button sound"
                sub={volumeCueCapable
                  ? 'plays a short, low beep with a quick decay when idle; repeats at maximum'
                  : 'needs newer firmware on this Echo'}
                disabled={!volumeCueCapable}
                value={config.volumeButtonSound ?? true}
                onChange={v => set('volumeButtonSound', v)}/>
            </div>
          </div>
        </div>
        {/* Hidden on an Echo that voices its own speaker (stock_sound,
            #229): its firmware keeps the guard on whatever this says, and
            this is the only control in the section. Shown in the fleet view
            and for an offline Echo, where it still governs older firmware
            and the headphone jack. */}
        {!stockSoundCapable && (
        <StageAdvanced open={advPlay} onToggle={() => setAdvPlay(o => !o)} disabledStyle={inputStyle}>
          <div style={inputStyle}>
            <Toggle label="Speaker protection"
              sub="keeps bass the driver can't deliver from muddying the midrange — leave on"
              value={config.bassGuardEnabled ?? true} onChange={v => set('bassGuardEnabled', v)}/>
          </div>
          <div style={{ marginTop: 'var(--space-4)', fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', lineHeight: 1.6 }}>
            The speaker cannot reproduce the lowest frequencies, and feeding
            them to it costs cone movement that muddies everything above.
            Removing them is what keeps the midrange clean. The change is
            subtle by design and there is no reason to turn it off.
          </div>
        </StageAdvanced>
        )}
      </Stage>

      {/* 02 WAKE WORD */}
      <Stage n="02" title="Wake word"
        chips={<ScopeChip tone="controller">Controller</ScopeChip>}
        desc="The words this Echo wakes to. It listens for them itself unless Wake word detection below says the controller does. Sensitivity sets how sure it must be; when the controller listens, near-misses are counted on the Activity tab."
        scope={scopeEl('wakeword')} dim={secStyle('wakeword')}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-12)', alignItems: 'start' }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-3)', ...inputStyle }}>
            {WW_MODELS.map(m => wakeTile({ value: m.value, label: m.label, sub: m.value }))}
            {[...customModels, ...(orphanModel ? [orphanModel] : [])].map(m => wakeTile({
              value: m.path, label: wwModelLabel(m.path), subTitle: m.file, missing: m.missing,
              sub: m.missing ? 'missing file' : `custom · ${m.file}`,
              onDelete: m.missing ? null : () => deleteWakeModel(m) }))}
            <div {...asButton(() => { if (!disabled) wwFileRef.current?.click(); }, { disabled })} style={{
              background: 'linear-gradient(160deg,var(--raised),var(--surface))',
              border: '1px dashed var(--border-hard)', borderRadius: 'var(--radius-lg)', padding: 'var(--space-4) var(--space-5)',
              cursor: disabled ? 'default' : 'pointer', opacity: 0.85,
            }}>
              <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600, color: 'var(--text2)' }}>+ Custom model</div>
              <div style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)', marginTop: 'var(--space-1)' }}>upload .onnx (oww_forge)</div>
              <input ref={wwFileRef} type="file" accept=".onnx" style={{ display: 'none' }}
                onChange={e => { uploadWakeModel(e.target.files[0]); e.target.value = ''; }}/>
            </div>
          </div>
          <div>
            <div style={inputStyle}>
              <Slider label="Sensitivity" sub={bar.source === 'model'
                  ? "the model's own setting — slide toward Precise if ordinary speech wakes the Echo"
                  : "wake confidence needed — slide toward Precise if ordinary speech wakes the Echo"}
                value={wakeTrackFor(wakeT)}
                min={WAKE_T_MIN} max={WAKE_T_MAX} step={WAKE_T_STEP}
                formatValue={() => wakeT.toFixed(3)}
                onChange={v => set('owwThreshold', reflectT(v))}/>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginTop: -12 }}>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Precise</span>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Eager</span>
              </div>
              {bar.source === 'set' && bar.rec != null && !disabled && (
                <div {...asButton(() => set('owwThreshold', WAKE_SEED))}
                  style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--accent)', cursor: 'pointer', marginTop: 'var(--space-2)' }}>
                  Use the model's setting ({bar.rec.toFixed(2)})
                </div>
              )}
            </div>
            <div className="em-field" style={{ marginTop: 'var(--space-8)', ...inputStyle }}>
              <div className="em-field__label">Second wake word</div>
              <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600, color: 'var(--text)', marginTop: 'var(--space-3)' }}>
                {config.owwModel2 ? wwModelLabel(config.owwModel2) : 'None'}
              </div>
              <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginTop: 'var(--space-2)' }}>
                {!word2Ok
                  ? (config.owwModel2
                      ? "saved, but this Echo's firmware hears one word — update it to use both"
                      : "this Echo's firmware hears one word — update it to add a second")
                  : (config.owwModel2
                      ? 'also wakes this Echo; both go to your main assistant'
                      : 'tap 2 on a wake word to add a second')}
              </div>
              {word2Ok && config.owwModel2 && (<div style={{ marginTop: 'var(--space-6)' }}>
                <Slider label="Second word sensitivity" sub={bar2.source === 'model' ? "the model's own setting" : 'wake confidence needed for the second word'}
                  value={wakeTrackFor(bar2.value)}
                  min={WAKE_T_MIN} max={WAKE_T_MAX} step={WAKE_T_STEP}
                  formatValue={() => bar2.value.toFixed(3)}
                  onChange={v => set('owwThreshold2', reflectT(v))}/>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginTop: -12 }}>
                  <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Precise</span>
                  <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Eager</span>
                </div>
                {bar2.source === 'set' && bar2.rec != null && !disabled && (
                  <div {...asButton(() => set('owwThreshold2', WAKE_SEED))}
                    style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--accent)', cursor: 'pointer', marginTop: 'var(--space-2)' }}>
                    Use the model's setting ({bar2.rec.toFixed(2)})
                  </div>
                )}
              </div>)}
            </div>
            <div style={{ marginTop: 'var(--space-8)', ...inputStyle }}>
              <Toggle label="Speex denoise" sub="cleans audio before scoring — try in noisy rooms" value={config.owwSpeexNs ?? false} onChange={v => set('owwSpeexNs', v)}/>
              <Toggle label="Barge-in" sub="wake word interrupts playback — enable AEC first" value={config.bargeInEnabled ?? false} onChange={v => set('bargeInEnabled', v)}/>
              <Slider label="Barge threshold" sub="wake confidence needed during playback — raise it if a response cuts itself short"
                value={bargeTrack} min={BARGE_T_MIN} max={BARGE_T_MAX} step={BARGE_T_STEP}
                formatValue={() => bargeT.toFixed(2)}
                onChange={v => set('bargeInThreshold', reflectBarge(v))}/>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginTop: -12 }}>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Precise</span>
                <span style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>Eager</span>
              </div>
              <Slider label="Arbitration window" sub="ms within which Echoes that hear you count as one request, and one answers; 0 disables" value={config.wakeArbitrationMs ?? 700} min={0} max={2000} step={50} unit="ms" onChange={v => set('wakeArbitrationMs', v)}/>
              <Toggle label="Save wake-word samples"
                sub={onDeviceMode(config) === 'off'
                  ? 'saves clips for review in Activity'
                  : "only works with wake word detection On the controller"}
                disabled={onDeviceMode(config) !== 'off'}
                value={config.wakeClipCapture ?? false} onChange={v => set('wakeClipCapture', v)}/>
              <Slider label="Minimum sample score" sub="lower catches more near-misses, but more ordinary speech too"
                disabled={onDeviceMode(config) !== 'off'}
                value={config.wakeClipMinScore ?? 0.20} min={0.05} max={0.95} step={0.01} formatValue={v => v.toFixed(2)} onChange={v => set('wakeClipMinScore', v)}/>
              <Slider label="Clips kept per device" sub="how many captured clips are kept for review — oldest are pruned as new ones arrive"
                disabled={onDeviceMode(config) !== 'off'}
                value={config.wakeClipKeep ?? 50} min={10} max={500} step={10} unit="clips"
                formatValue={v => Math.round(v)} onChange={v => set('wakeClipKeep', Math.round(v))}/>
              {/* Accessibility first: the ring is the only other sign the Echo
                  is listening. Disabled with the reason on firmware that cannot
                  play it, never a switch that saves and stays silent. */}
              <Toggle label="Wake sound"
                sub={wakeCueCapable ? 'a short rising tone when the Echo hears the wake word' : 'needs newer firmware on this Echo'}
                disabled={!wakeCueCapable}
                value={config.wakeSound ?? false}
                onChange={v => set('wakeSound', v)}/>
              {wakeCueCapable && (config.wakeSound ?? false) && (
                <Select label="Wake sound level"
                  value={config.wakeSoundLevel ?? 'medium'}
                  options={[
                    { value: 'quiet',  label: 'Quiet' },
                    { value: 'medium', label: 'Medium' },
                    { value: 'loud',   label: 'Loud' },
                  ]}
                  onChange={v => set('wakeSoundLevel', v)}/>
              )}
              {/* Where the wake word is detected (docs/listening.md). Two
                  choices; "shadow" is a developer diagnostic, set through the
                  API and shown here only on an Echo already in it, labelled as
                  the streaming mode it is. "On this Echo" needs oww_trigger —
                  shadow shipped first and there is firmware in the field that
                  scores and reports without being able to act on it. */}
              <Select
                label="Wake word detection"
                sub={!shadowCapable
                  ? 'needs newer firmware on this Echo — the controller listens for now'
                  : onDeviceMode(config) === 'on'
                    ? (localCapable
                        ? 'the Echo listens for the wake word itself and sends nothing until it hears it — then only what you say, until you stop'
                        : "this Echo's firmware still streams all the time in this mode — update it for private listening")
                    : onDeviceMode(config) === 'shadow'
                      ? 'diagnostic: streams all the time, and both the Echo and the controller score it so Activity can compare them'
                      : 'streams the microphone to the controller all the time, on your network, and the controller listens for the wake word'}
                value={onDeviceMode(config)}
                options={[
                  // Needs the runtime + models installed as well as the
                  // capability, which the Updates tab does — an Echo without
                  // them reports itself degraded (button only) below.
                  { value: 'on',  label: 'On this Echo',      disabled: !triggerCapable },
                  { value: 'off', label: 'On the controller' },
                  ...(onDeviceMode(config) === 'shadow'
                    ? [{ value: 'shadow', label: 'Diagnostic (streams)' }] : []),
                ]}
                onChange={v => set('owwOnDevice', v)}/>
              {listen && (
                <div className="em-label" style={{ marginTop: 'var(--space-3)',
                  color: listen.state === 'degraded' ? 'var(--warn)' : 'var(--muted)' }}>
                  {listenStatusText(listen)}
                </div>
              )}
              {onDeviceMode(config) !== 'off' && shadowCapable && (
                <div className="em-label" style={{ marginTop: 'var(--space-3)', color: 'var(--muted)' }}>
                  Needs the wake word runtime installed on this Echo (Updates tab) — costs ~0.4 of a core while it runs.
                </div>              )}
            </div>
          </div>
        </div>
      </Stage>

      {/* 03 MICROPHONES */}
      <Stage n="03" title="Microphones"
        chips={<ScopeChip tone="device">Device</ScopeChip>}
        desc="Capture from the 7-mic array. Presets steer which perimeter mic is used during voice turns — wake-word listening always uses the centre mic. Gain here is the only gain in the wake path: it sets the level everything downstream hears."
        scope={scopeEl('microphones')} dim={secStyle('microphones')}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: 'auto 1fr', gap: 'var(--space-10)', alignItems: 'center' }}>
          <DeviceDiagram
            activeMics={PRESETS[currentPreset].activeMics}
            patternType={PRESETS[currentPreset].patternType}
          />
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 'var(--space-3)', ...inputStyle }}>
            {Object.entries(PRESETS).map(([key, p]) => (
              <div key={key} {...asButton(() => selectPreset(key), { pressed: currentPreset === key })} style={{
                background: currentPreset === key
                  ? 'linear-gradient(160deg,var(--accent-tint),var(--accent-line))'
                  : 'linear-gradient(160deg,var(--raised),var(--surface))',
                border: `1px solid ${currentPreset === key ? 'var(--accent)' : 'var(--border-soft)'}`,
                borderRadius: 'var(--radius-xl)', padding: 'var(--space-4) var(--space-3)',
                cursor: disabled ? 'default' : 'pointer',
                display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 'var(--space-3)',
                transition: 'border-color 0.15s, background 0.15s',
              }}>
                <DeviceDiagramMini activeMics={p.activeMics} patternType={p.patternType}/>
                <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--text2)' }}>
                  {key.charAt(0).toUpperCase() + key.slice(1)}
                </div>
              </div>
            ))}
          </div>
        </div>
        <StageAdvanced open={advMics} onToggle={() => setAdvMics(o => !o)} disabledStyle={inputStyle}>
          <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-2) var(--space-12)' }}>
            <Slider label="MICPGA" sub="analog gain, before the ADC" value={config.adcMicpga ?? 40} min={0} max={59} onChange={v => set('adcMicpga', v)}/>
            <Slider label="Digital gain" sub="ADC digital gain — affects wake + turns" value={config.adcDigitalGain ?? 88} min={0} max={100} onChange={v => set('adcDigitalGain', v)}/>
            <Slider label="Mic gain" sub="fixed gain on the 24-bit capture, pre-16-bit stream" value={config.micGainDb ?? 24} min={0} max={42} unit="dB" onChange={v => set('micGainDb', v)}/>
            <Slider label="Beam angle" sub="-1 = auto (onset-ratio selection)" value={config.beamAngle ?? -1} min={-1} max={359} step={1} onChange={v => set('beamAngle', v)}/>
            <Toggle label="Beamforming" sub="perimeter mic lock during turns" value={config.beamformingEnabled ?? false} onChange={v => set('beamformingEnabled', v)}/>
            <Toggle label="Echo cancel (AEC)" sub="subtracts the device's own playback — wake + turns" value={config.aecEnabled ?? false} onChange={v => set('aecEnabled', v)}/>
            <Toggle label="Noise suppression" sub="DTLN denoise on speech-to-text audio only — helps fans/hum, not TV speech" value={config.nsAsr ?? false} onChange={v => set('nsAsr', v)}/>
            <Slider label="AEC delay"
              sub={hwEchoRef
                ? 'not used — this device has a hardware echo reference'
                : 'playback write-to-ear latency compensation'}
              disabled={hwEchoRef}
              value={config.aecDelayMs ?? 250} min={0} max={1000} step={10} unit="ms" onChange={v => set('aecDelayMs', v)}/>
            <Slider label="AEC tail"
              sub={hwEchoRef
                ? 'fixed at 64ms — this device has a hardware echo reference'
                : 'filter length — residual delay error + room reverb'}
              disabled={hwEchoRef}
              value={config.aecTailMs ?? 300} min={50} max={500} step={10} unit="ms" onChange={v => set('aecTailMs', v)}/>
            {/* Three values, so a select. "Auto" is right almost always —
                these exist so the two reference paths can be compared on one
                device without editing an init script on it and restarting
                the server, which is how that measurement stayed undone. */}
            <Select
              label="Echo reference"
              sub={!hwRefCapable
                ? 'needs newer firmware on this Echo — the software tap is the only source it has'
                : (config.aecRefSource ?? 'auto') === 'hw'
                  ? 'pinned to the playback loopback in the mic capture — no delay to compensate, but a board without one cancels nothing'
                  : (config.aecRefSource ?? 'auto') === 'sw'
                    ? 'pinned to the tap at the speaker write — uses the AEC delay above, and re-converges after every volume change'
                    : hwEchoRef
                      ? 'detected: using the hardware loopback on this Echo'
                      : 'detects the hardware loopback, falls back to the software tap'}
              value={String(config.aecRefSource ?? 'auto').toLowerCase()}
              options={[
                { value: 'auto', label: 'Auto' },
                { value: 'hw',   label: 'Hardware', disabled: !hwRefCapable },
                { value: 'sw',   label: 'Software tap' },
              ]}
              onChange={v => set('aecRefSource', v)}/>
            <Toggle label="Save utterances" sub="keeps the last 10 turns' mic audio on the server — play or download from Activity" value={config.saveUtterances ?? false} onChange={v => set('saveUtterances', v)}/>
          </div>
          {/* An escape hatch for a dead centre mic (#705). Disabled with the
              reason on firmware that ignores the key. */}
          <Select label="Wake word microphone"
            sub={wakeMicCapable
              ? 'Centre unless that mic has failed; MK1 to MK6 are the ones around the edge'
              : 'needs newer firmware on this Echo'}
            disabled={!wakeMicCapable}
            value={config.wakeMic ?? 0}
            options={[
              { value: 0, label: 'Centre' },
              { value: 1, label: 'MK1' }, { value: 2, label: 'MK2' },
              { value: 3, label: 'MK3' }, { value: 4, label: 'MK4' },
              { value: 5, label: 'MK5' }, { value: 6, label: 'MK6' },
            ]}
            onChange={v => set('wakeMic', v)}/>
        </StageAdvanced>
      </Stage>

      {/* 04 RING */}
      <Stage n="04" title="Ring"
        chips={<ScopeChip tone="controller">Controller</ScopeChip>}
        desc="Colours for the LED ring during conversations — the solid listening ring and the thinking spinner. The red mute ring and cyan volume arc never change; red always means the mics are off."
        scope={scopeEl('ring')} dim={secStyle('ring')}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1.4fr 1fr', gap: 'var(--space-12)', alignItems: 'start' }}>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-3)', ...inputStyle }}>
            {RING_SCENES.map(sc => (
              <div key={sc.value} {...asButton(() => set('ledScene', sc.value), { pressed: (config.ledScene ?? 'standard') === sc.value })} style={{
                background: (config.ledScene ?? 'standard') === sc.value
                  ? 'linear-gradient(160deg,var(--accent-tint),var(--accent-line))'
                  : 'linear-gradient(160deg,var(--raised),var(--surface))',
                border: `1px solid ${(config.ledScene ?? 'standard') === sc.value ? 'var(--accent)' : 'var(--border-soft)'}`,
                borderRadius: 'var(--radius-lg)', padding: 'var(--space-4) var(--space-5)',
                cursor: disabled ? 'default' : 'pointer',
                transition: 'border-color 0.15s, background 0.15s',
              }}>
                <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600, color: 'var(--text)' }}>{sc.label}</div>
                <div style={{ display: 'flex', gap: 'var(--space-2)', marginTop: 'var(--space-2)' }}>
                  {(sc.value === 'custom'
                    ? [config.ledListenColor ?? '#00b400', config.ledThinkColor ?? '#00c800']
                    : sc.swatches
                  ).map((c, i) => (
                    <span key={i} style={{ width: 10, height: 10, borderRadius: '50%', background: c, border: '1px solid rgba(0,0,0,0.15)' }}/>
                  ))}
                </div>
              </div>
            ))}
          </div>
          {(config.ledScene ?? 'standard') === 'custom' && (
            <div style={inputStyle}>
              <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--text2)', marginBottom: 'var(--space-4)' }}>Custom colours</div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-5)', marginBottom: 'var(--space-5)' }}>
                <input type="color" value={config.ledListenColor ?? '#00b400'} disabled={disabled}
                  onChange={e => set('ledListenColor', e.target.value)}
                  style={{ width: 36, height: 28, padding: 0, border: '1px solid var(--border)', borderRadius: 'var(--radius-md)', background: 'none', cursor: 'pointer' }}/>
                <div>
                  <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600 }}>Listening</div>
                  <div style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>solid ring while recording</div>
                </div>
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-5)' }}>
                <input type="color" value={config.ledThinkColor ?? '#00c800'} disabled={disabled}
                  onChange={e => set('ledThinkColor', e.target.value)}
                  style={{ width: 36, height: 28, padding: 0, border: '1px solid var(--border)', borderRadius: 'var(--radius-md)', background: 'none', cursor: 'pointer' }}/>
                <div>
                  <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-base)', fontWeight: 600 }}>Thinking</div>
                  <div style={{ fontFamily: mono, fontSize: 'var(--fs-xs)', color: 'var(--muted)' }}>spinner while processing</div>
                </div>
              </div>
            </div>
          )}
        </div>
        <div style={{ marginTop: 'var(--space-7)', ...inputStyle }}>
          <Toggle label="Festive mode"
            sub="a slow, dim red and green chase while the Echo is idle"
            value={config.ledFestive ?? false}
            onChange={v => set('ledFestive', v)}/>
          <Toggle label="Remote volume arc"
            sub={remoteVolumeArcCapable ? 'shows the cyan level arc for non-zero Home Assistant and other remote volume changes' : 'needs newer firmware on this Echo'}
            disabled={!remoteVolumeArcCapable}
            value={config.remoteVolumeArc ?? false}
            onChange={v => set('remoteVolumeArc', v)}/>
        </div>
        <StageAdvanced open={advRing} onToggle={() => setAdvRing(o => !o)} disabledStyle={inputStyle}>
          <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--text2)', lineHeight: 1.6, marginBottom: 'var(--space-6)' }}>
            While a response plays, the ring throbs with the live speaker level. These shape how
            hard it throbs — the device renders it locally, so changes apply on the next response
            with no restart. Defaults are tuned for speech; raise Decay and Gamma for a punchier
            ring, lower them for a calmer one.
          </div>
          <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 'var(--space-2) var(--space-12)' }}>
            <Slider label="Decay" sub="how fast it falls — higher tracks individual syllables"
              value={config.meterDecay ?? 0.30} min={0.02} max={1} step={0.02}
              onChange={v => set('meterDecay', v)}/>
            <Slider label="Attack" sub="how fast it rises on a peak"
              value={config.meterAttack ?? 0.6} min={0.05} max={1} step={0.05}
              onChange={v => set('meterAttack', v)}/>
            <Slider label="Gamma" sub="contrast — higher makes the swing more visible"
              value={config.meterGamma ?? 2.2} min={1} max={3.5} step={0.1}
              onChange={v => set('meterGamma', v)}/>
            <Slider label="Floor" sub="brightness during silence; 0 = fully dark between words"
              value={config.meterFloor ?? 0.06} min={0} max={0.6} step={0.02}
              onChange={v => set('meterFloor', v)}/>
            <Slider label="Reference" sub="speaker level mapped to full brightness — lower = more sensitive"
              value={config.meterRef ?? 0.22} min={0.02} max={1} step={0.02}
              onChange={v => set('meterRef', v)}/>
            <Slider label="Curve" sub="below 1 lifts quiet consonants into view"
              value={config.meterCurve ?? 0.7} min={0.3} max={2} step={0.05}
              onChange={v => set('meterCurve', v)}/>
          </div>
        </StageAdvanced>
      </Stage>

      {/* 05 ADVANCED — button-turn internals: processing + speech gate */}
      <Stage n="05" title="Advanced"
        chips={<><ScopeChip tone="device">Device</ScopeChip><ScopeChip>Button turns only</ScopeChip></>}
        desc="Everything here affects only bounded button-press turns — except the action button setting, which decides whether a tap starts one at all, and the USB console and controller address, which are not about turns. Wake-word turns stream continuously — Home Assistant's VAD endpoints them, and the controller closes accidental wakes after 5s of silence relative to the room's measured noise floor — so none of these settings touch the wake path."
        scope={scopeEl('advanced')} dim={secStyle('advanced')}>
        {subHeader('Action button', true)}
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0 var(--space-12)', ...inputStyle }}>
          {/* Offered only when the device says it can measure a hold. The
              value still reads through holdCapable so an incapable device
              shows the switch off rather than showing a stored true it
              cannot honour. */}
          <Toggle label="Tap sends an event" disabled={!holdCapable}
            sub={holdCapable
              ? "tap fires the HA action-button event instead of starting a turn — hold still fires 'long'; the button can no longer cancel a response. A tap is easy to trigger by accident and the button is unauthenticated — bind destructive automations to 'long' instead"
              : 'needs newer firmware on this Echo — it has no action-button event for a tap to fire'}
            value={holdCapable && (config.buttonSingleTapEvent ?? false)}
            onChange={v => set('buttonSingleTapEvent', v)}/>
          <Slider label="Multi-tap window" sub="0 = off. Coalesces quick taps into double/triple, at the cost of delaying every tap by this much. Needs 'Tap sends an event'" value={config.buttonMultiTapMs ?? 0} min={0} max={600} step={50} unit="ms" disabled={!(holdCapable && (config.buttonSingleTapEvent ?? false))} onChange={v => set('buttonMultiTapMs', v)}/>
        </div>
        {subHeader('USB console')}
        <div style={{ ...inputStyle }}>
          <PasswordField
            label="Console password"
            disabled={!emosFleet}
            sub={emosFleet
              ? "prompts before the USB serial console hands over a root shell. Applies to emOS devices only — FireOS uses adb. Fleet-wide, and pushed straight to every connected device on save; one that is offline picks it up when it reconnects. Forgetting it costs a reflash, not a device."
              : 'every device in this fleet runs FireOS, which uses adb for USB access — this setting would do nothing'}
            isSet={config.consolePassword === '__unchanged__'}
            onChange={v => set('consolePassword', v)}/>
          {/* The gate runs when init SPAWNS the console, not per keystroke, so
              a session authenticated before a change keeps its old behaviour
              until something ends it. That is what this ends. */}
          <NumberField
            label="Console idle timeout"
            sub={emosFleet
              ? 'minutes of no typing before the USB console logs out, 0-90. 0 = never. A long command is not interrupted — only an idle prompt.'
              : 'every device in this fleet runs FireOS, which uses adb for USB access — this setting would do nothing'}
            value={config.consoleTimeoutMin ?? 0}
            min={0} max={90} unit="min"
            disabled={!emosFleet}
            onChange={v => set('consoleTimeoutMin', v)}/>
        </div>
        {subHeader('SSH')}
        <div style={{ ...inputStyle }}>
          {/* Per Echo, never fleet: the fleet view says where it lives. */}
          {sshPanel || <div style={{ fontFamily: 'var(--font-mono)', fontSize: 'var(--fs-sm)', color: 'var(--muted)' }}>
            {scoped ? 'Needs emOS on this Echo, with an image that includes SSH.' : 'Turned on per Echo, in that Echo\'s config.'}
          </div>}
        </div>
        {subHeader('Controller address')}
        <div style={{ ...inputStyle }}>
          <ControllerEndpointsField readOnly={scoped || disabled}
            value={config.controllerEndpoints}
            onChange={v => onChange('controllerEndpoints', v)}/>
        </div>
        {subHeader('Turn processing')}
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0 var(--space-12)', ...inputStyle }}>
          <Toggle label="Auto gain (AGC)" sub="levels button-turn speech; never the wake stream" value={config.agcEnabled ?? true} onChange={v => set('agcEnabled', v)}/>
        </div>
        {subHeader('Speech gate')}
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 'var(--space-2) var(--space-10)', ...inputStyle }}>
          <Slider label="Threshold" sub="RMS above this = speech (pre-gain units)" value={config.vadThreshold ?? 0.001} min={0.0001} max={0.02} step={0.0001} onChange={v => set('vadThreshold', v)}/>
          <Slider label="Speech gate" sub="speech needed to open" value={config.vadSpeechMs ?? 160} min={32} max={320} step={32} unit="ms" onChange={v => set('vadSpeechMs', v)}/>
          <Slider label="Silence gate" sub="silence needed to close" value={config.vadSilenceMs ?? 800} min={200} max={2000} step={100} unit="ms" onChange={v => set('vadSilenceMs', v)}/>
        </div>
      </Stage>

      {/* 06 BLUETOOTH */}
      <Stage n="06" title="Bluetooth"
        chips={<><ScopeChip tone="device">Device</ScopeChip><ScopeChip tone="controller">Controller</ScopeChip></>}
        desc="Turns the device into a Home Assistant Bluetooth proxy: it passively listens for BLE advertisements (presence beacons, temperature sensors) and forwards them to HA as a separate ESPHome device — independent of the voice assistant. Enabling permanently switches the Dot's Bluetooth chip away from Android's stack (Bluetooth speaker pairing, never used by EchoMuse, stops being possible)."
        scope={scopeEl('bluetooth')} dim={secStyle('bluetooth')}
        after={(config.bleProxyConnections ?? false) ? blePanel : null}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0 var(--space-12)', ...inputStyle }}>
          <Toggle label="Bluetooth proxy" sub="passive BLE scan → HA (Bermuda, BLE sensors)" value={config.bleProxyEnabled ?? false} onChange={v => set('bleProxyEnabled', v)}/>
          <Toggle label="Allow connections"
            sub={bleConnectCapable ? 'proxy goes offline in HA until you enter its key' : 'needs newer firmware on this Echo'}
            disabled={!bleConnectCapable || !(config.bleProxyEnabled ?? false)}
            value={config.bleProxyConnections ?? false}
            onChange={v => set('bleProxyConnections', v)}/>
        </div>
      </Stage>

      {/* 07 SENDSPIN */}
      <Stage n="07" title="Sendspin"
        chips={<ScopeChip tone="device">Device</ScopeChip>}
        desc="Makes the Echo a Sendspin player, so Music Assistant can group it with other speakers and play to all of them in sync. Music Assistant connects to the Echo directly. Music from Home Assistant still takes priority and leaves the group. Early Access."
        scope={scopeEl('sendspin')} dim={secStyle('sendspin')}
        after={(config.sendspinEnabled ?? false) ? sendspinPanel : null}>
        <div className="em-grid2" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0 var(--space-12)', ...inputStyle }}>
          <Toggle label="Sendspin player"
            sub={sendspinCapable ? 'Music Assistant finds it on the network' : 'needs newer firmware on this Echo'}
            disabled={!sendspinCapable}
            value={config.sendspinEnabled ?? false}
            onChange={v => set('sendspinEnabled', v)}/>
          <Toggle label="Play without pairing"
            sub="any server Music Assistant approves; less secure"
            disabled={!sendspinCapable || !(config.sendspinEnabled ?? false)}
            value={config.sendspinUnpaired ?? false}
            onChange={v => set('sendspinUnpaired', v)}/>
        </div>
      </Stage>
    </div>
  );
}

// BleProxyKey: one Echo's Bluetooth connection slots, and the encryption key
// Home Assistant asks for once connections are on (the proxy's port requires
// it from then). Fetched on request and never kept, like the Sendspin token.
function BleProxyKey({ deviceId, status, isAdmin }) {
  const mono = "var(--font-mono)";
  const [key, setKey] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  const show = async () => {
    setBusy(true); setError('');
    try {
      const r = await API.get(`/api/devices/${deviceId}/ble_proxy/key`);
      setKey(r.key);
    } catch (e) {
      setError(e.error || e.message || 'Could not get the key');
    } finally {
      setBusy(false);
    }
  };
  const copy = () => {
    navigator.clipboard.writeText(key).then(() => setCopied(true)).catch(() => {});
  };

  const on = !!(status && status.connections);
  let line = 'Save to turn connections on';
  if (on) {
    line = status.slotsLimit
      ? `${status.slotsFree} of ${status.slotsLimit} connections free`
      : 'Waiting for the Echo';
    if (!status.haConnected) line += ' · Home Assistant not connected';
  }

  return (
    <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--text2)', display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>
      <div>{line}</div>
      {on && isAdmin && !key && (
        <div><Pill small disabled={busy} onClick={show}>{busy ? 'Fetching…' : 'Show encryption key'}</Pill></div>
      )}
      {key && (
        <div style={{ display: 'flex', gap: 'var(--space-4)', alignItems: 'center', flexWrap: 'wrap', minWidth: 0 }}>
          <span style={{ wordBreak: 'break-all', userSelect: 'all' }}>{key}</span>
          <Pill small onClick={copy}>{copied ? 'Copied' : 'Copy'}</Pill>
          <Pill small onClick={() => { setKey(null); setCopied(false); }}>Hide</Pill>
        </div>
      )}
      {key && <div style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)' }}>Home Assistant asks for this on the BT Proxy device. Anyone with it can use this Echo's connections.</div>}
      {error && <div style={{ color: 'var(--error)' }}>{error}</div>}
    </div>
  );
}

// SshAccess: emOS's SSH server for ONE Echo. Saved on its own, not with
// "Push config": the keys are this Echo's, never the fleet's
// (em_config_sections.DEVICE_KEYS). The status line is what the Echo
// REPORTS (listening on 22, host key fingerprint), never the setting.
function SshAccess({ deviceId, status, own, isAdmin }) {
  const mono = "var(--font-mono)";
  const [on, setOn] = useState(!!own.sshEnabled);
  const [keys, setKeys] = useState(own.sshAuthorizedKeys || '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [saved, setSaved] = useState(false);
  const dirty = on !== !!own.sshEnabled || keys !== (own.sshAuthorizedKeys || '');

  const save = async () => {
    setBusy(true); setError(''); setSaved(false);
    try {
      const r = await API.post(`/api/devices/${deviceId}/ssh`, { enabled: on, authorized_keys: keys });
      setKeys(r.authorized_keys);  // normalised, as stored
      setSaved(true);
    } catch (e) {
      setError(e.error || e.message || 'Could not save');
    } finally {
      setBusy(false);
    }
  };

  let line = 'Waiting for the Echo';
  if (status) line = status.listening ? 'Listening on port 22' : 'Not listening';
  return (
    <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--text2)', display: 'flex', flexDirection: 'column', gap: 'var(--space-4)', minWidth: 0 }}>
      <Toggle label="SSH" disabled={!isAdmin}
        sub="root login with the keys below; runs even when EchoMuse does not"
        value={on} onChange={setOn}/>
      <label style={{ display: 'flex', flexDirection: 'column', gap: 'var(--space-2)', minWidth: 0 }}>
        <span style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)' }}>Public keys (ssh-ed25519, one per line)</span>
        <textarea value={keys} disabled={!isAdmin} rows={3} spellCheck={false}
          onChange={e => setKeys(e.target.value)}
          placeholder="ssh-ed25519 AAAA… you@laptop"
          style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', width: '100%', boxSizing: 'border-box', resize: 'vertical' }}/>
      </label>
      <div>{line}</div>
      {status && status.hostKey && (
        <div style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)', wordBreak: 'break-all' }}>
          Host key {status.hostKey}
        </div>
      )}
      {isAdmin && dirty && (
        <div><Pill small disabled={busy} onClick={save}>{busy ? 'Saving…' : 'Save SSH'}</Pill></div>
      )}
      {saved && !dirty && <div style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)' }}>Saved</div>}
      {error && <div style={{ color: 'var(--error)' }}>{error}</div>}
    </div>
  );
}

// SendspinPairing: one Echo's player status, and the pairing token to paste
// into Music Assistant (Settings → Players → the Echo → Pair with token). The
// token is fetched from the Echo on request and never kept: it carries the
// Echo's pairing key.
function SendspinPairing({ deviceId, status, isAdmin }) {
  const mono = "var(--font-mono)";
  const [token, setToken] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  const show = async () => {
    setBusy(true); setError('');
    try {
      const r = await API.get(`/api/devices/${deviceId}/sendspin/token`);
      setToken(r.token);
    } catch (e) {
      setError(e.error || e.message || 'Could not get the token');
    } finally {
      setBusy(false);
    }
  };
  const copy = () => {
    navigator.clipboard.writeText(token).then(() => setCopied(true)).catch(() => {});
  };

  let line = 'Starting';
  if (status) {
    switch (status.state) {
      case 'listening': line = 'Waiting for Music Assistant'; break;
      case 'connected': line = `Connected to ${status.server}`; break;
      case 'playing':   line = status.group ? `Playing in ${status.group}` : 'Playing'; break;
      case 'busy':      line = 'Home Assistant is playing, so it left its group'; break;
      case 'error':     line = `Not running: ${status.error}`; break;
      default:          line = status.state || 'Starting';
    }
    if ((status.state === 'connected' || status.state === 'playing') && !status.paired) line += ' · unpaired';
  }
  const paired = status && status.pairedWith > 0
    ? `paired with ${status.pairedWith} server${status.pairedWith === 1 ? '' : 's'}` : 'not paired';

  return (
    <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--text2)', display: 'flex', flexDirection: 'column', gap: 'var(--space-4)' }}>
      <div>{line} <span style={{ color: 'var(--muted)' }}>· {paired}</span></div>
      {isAdmin && !token && (
        <div><Pill small disabled={busy} onClick={show}>{busy ? 'Asking the Echo…' : 'Show pairing token'}</Pill></div>
      )}
      {token && (
        <div style={{ display: 'flex', gap: 'var(--space-4)', alignItems: 'center', flexWrap: 'wrap', minWidth: 0 }}>
          <span style={{ wordBreak: 'break-all', userSelect: 'all' }}>{token}</span>
          <Pill small onClick={copy}>{copied ? 'Copied' : 'Copy'}</Pill>
          <Pill small onClick={() => { setToken(null); setCopied(false); }}>Hide</Pill>
        </div>
      )}
      {token && <div style={{ color: 'var(--muted)', fontSize: 'var(--fs-sm)' }}>In Music Assistant, pair this player with the token. Anyone with it can pair with this Echo.</div>}
      {error && <div style={{ color: 'var(--error)' }}>{error}</div>}
    </div>
  );
}


// ─── Deploy-all modal ─────────────────────────────────────────────────────────
// Fleet-wide OTA from the main dashboard. Uses POST /api/releases/deploy
// (deploys the latest GitHub release to every connected, approved,
// non-current device). Progress is read live from the `devices` prop —
// the parent's WebSocket keeps it fresh, so each row updates as devices
// drop for reboot and reconnect on the new version.

function DeployAllModal({ release, devices, deployState, onStarted, onDismiss, onClose }) {
  const mono = "var(--font-mono)";
  const [running, setRunning] = useState(false);
  const [error, setError]     = useState('');
  // Guard against setState after the modal is closed mid-request — the deploy
  // POST returns fast (server backgrounds the work), but closing during that
  // window otherwise logs a React unmounted-update error.
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  // The view is driven by the persisted deployState (survives close/reopen),
  // not local state. Present → show progress; absent → show the confirm screen.
  const view = deployState;
  const target = view?.version || release?.version;
  const byId = Object.fromEntries(devices.map(d => [d.device_id, d]));
  const eligible = devices.filter(d =>
    d.approved && d.connected && d.firmware_update);

  const SKIP_REASONS = {
    not_approved:       'not approved',
    already_current:    'already up to date',
    ahead_of_release:   'runs a newer build',
    update_in_progress: 'update already running',
  };

  function statusFor(id) {
    const d = byId[id];
    if (!d)                              return { text: 'unknown',      color: 'var(--muted)' };
    if (d.connected && d.firmware_ver === target)
                                         return { text: '✓ updated',    color: 'var(--ok)' };
    // A recorded failure is terminal — without this the row (and the header
    // progress pill) sat at "updating…" forever after an aborted update.
    if (d.update_error)                  return { text: `✗ ${d.update_error}`, color: 'var(--error)' };
    // Queued outranks "restarting…": a device waiting its turn has had nothing
    // sent to it, and a disconnected one in the queue is offline for its own
    // reasons, not because we restarted it.
    if (d.update_queued)                 return { text: 'queued',       color: 'var(--muted)' };
    // An update restarts the firmware on its new slot; the Echo itself does
    // not reboot.
    if (!d.connected)                    return { text: 'restarting…',  color: 'var(--warn)' };
    return { text: 'updating…', color: 'var(--accent)' };
  }

  const started = view?.started || [];
  // Failed counts as done — the deploy reached a terminal state for that
  // device, it just wasn't success.
  const terminal = id => {
    const d = byId[id];
    return d && ((d.connected && d.firmware_ver === target) || d.update_error);
  };
  const failedCount = started.filter(id => byId[id]?.update_error &&
    !(byId[id].connected && byId[id].firmware_ver === target)).length;
  const allDone = started.length > 0 && started.every(terminal);

  async function deploy() {
    setRunning(true); setError('');
    try {
      const res = await API.post('/api/releases/deploy', {});
      onStarted(res); // lift to App so it persists across close/reopen
    } catch (e) {
      if (mounted.current) setError(e.error || 'Deploy failed');
    }
    if (mounted.current) setRunning(false);
  }

  const label = d => d?.label || d?.device_id || '?';

  return (
    <div onClick={onClose} style={{ position: 'fixed', inset: 0, background: 'rgba(30,28,24,0.45)', zIndex: 60, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
      <div onClick={e => e.stopPropagation()} style={{ background: 'linear-gradient(170deg,var(--raised),var(--surface))', border: '1px solid var(--border)', borderRadius: 'var(--radius-card)', padding: 'var(--space-14) var(--space-16)', width: 440, maxWidth: '92vw', boxShadow: '0 24px 80px rgba(0,0,0,0.3)' }}>
        <div style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-xl)', fontWeight: 600, color: 'var(--text)', marginBottom: 'var(--space-2)' }}>
          Deploy to fleet
        </div>
        <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginBottom: 'var(--space-9)' }}>
          Target: {release?.version || '—'} · devices update over WiFi and auto-roll-back on failure
        </div>

        {!view ? (
          <>
            <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--text2)', marginBottom: 'var(--space-8)', lineHeight: 1.8 }}>
              {eligible.length === 0
                ? 'Every connected device is already on this version.'
                : <>Will update <b>{eligible.length}</b> device{eligible.length === 1 ? '' : 's'}:{' '}
                    {eligible.map(d => `${label(d)} (${d.firmware_ver || '?'})`).join(', ')}</>}
            </div>
            {error && <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--error)', marginBottom: 'var(--space-6)' }}>{error}</div>}
            <div style={{ display: 'flex', gap: 'var(--space-5)' }}>
              <Pill accent disabled={running || eligible.length === 0} onClick={deploy}>
                {running ? 'Starting…' : `Deploy ${release?.version || ''}`}
              </Pill>
              <Pill onClick={onClose}>Cancel</Pill>
            </div>
          </>
        ) : (
          <>
            {(view.started || []).map(id => {
              const s = statusFor(id);
              return (
                <div key={id} style={{ display: 'flex', justifyContent: 'space-between', fontFamily: mono, fontSize: 'var(--fs-md)', padding: 'var(--space-2) 0', borderBottom: '1px solid var(--hairline)' }}>
                  <span title={label(byId[id])} style={{ color: 'var(--text2)', ..._ROW_TEXT }}>{_middleEllipsis(label(byId[id]), 28)}</span>
                  <span title={byId[id]?.firmware_ver || undefined} style={{ color: s.color, ..._ROW_SIDE }}>{s.text} {byId[id]?.firmware_ver ? `· ${_middleEllipsis(byId[id].firmware_ver, 16, 7)}` : ''}</span>
                </div>
              );
            })}
            {(view.skipped || []).map(s => (
              <div key={s.device_id} style={{ display: 'flex', justifyContent: 'space-between', fontFamily: mono, fontSize: 'var(--fs-md)', padding: 'var(--space-2) 0', borderBottom: '1px solid var(--hairline)' }}>
                <span title={label(byId[s.device_id])} style={{ color: 'var(--muted)', ..._ROW_TEXT }}>{_middleEllipsis(label(byId[s.device_id]), 28)}</span>
                <span style={{ color: 'var(--muted)', ..._ROW_SIDE }}>skipped — {SKIP_REASONS[s.reason] || s.reason}</span>
              </div>
            ))}
            {(view.started || []).length === 0 && (view.skipped || []).length === 0 && (
              <div style={{ fontFamily: mono, fontSize: 'var(--fs-md)', color: 'var(--muted)' }}>Nothing to do.</div>
            )}
            <div style={{ fontFamily: mono, fontSize: 'var(--fs-sm)', color: 'var(--muted)', marginTop: 'var(--space-7)' }}>
              {allDone
                ? (failedCount > 0
                    ? `Finished — ${failedCount} device${failedCount === 1 ? '' : 's'} failed (see device logs).`
                    : 'All devices updated.')
                : 'Updates run in the background — you can close this and reopen it from the header to check progress.'}
            </div>
            <div style={{ marginTop: 'var(--space-7)', display: 'flex', gap: 'var(--space-5)' }}>
              {allDone
                ? <Pill accent onClick={() => { onDismiss(); onClose(); }}>Done</Pill>
                : <Pill onClick={onClose}>Close (keeps running)</Pill>}
            </div>
          </>
        )}
      </div>
    </div>
  );
}

// ─── SettingsPanel ─────────────────────────────────────────────────────────────
// Gear icon → modal with two tabs: Fleet Config and Account.

function SettingsPanel({ globalConfig, onGlobalConfigChange, onClose, username, isAdmin,
                        emosFleet = true, devices = [] }) {
  const overrides = fleetOverrides(devices);
  const [tab, setTab]             = useState('fleet');
  const [config, setConfig]       = useState({ ...globalConfig });
  const [dirty, setDirty]         = useState(false);
  const [saving, setSaving]       = useState(false);

  const [curPw, setCurPw]         = useState('');
  const [newPw, setNewPw]         = useState('');
  const [confirmPw, setConfirmPw] = useState('');
  const [pwSaving, setPwSaving]   = useState(false);
  const [pwMsg, setPwMsg]         = useState(null); // {ok, text}

  const [bundling, setBundling]   = useState(false);
  const [bundle, setBundle]       = useState(null);  // {url, name, bytes}
  const [bundleErr, setBundleErr] = useState(null);

  // #197: accounts and roles. The endpoints exist and are admin-only;
  // what was missing was any screen calling them, which left "the wrong
  // person opened the sidebar first" without an in-household recovery.
  const [users, setUsers]         = useState(null);
  const [usersMsg, setUsersMsg]   = useState(null);

  function loadUsers() {
    API.get('/api/users').then(setUsers)
       .catch(e => setUsersMsg({ ok: false, text: e.error || 'Failed to load users' }));
  }
  useEffect(() => { if (tab === 'users') loadUsers(); }, [tab]);

  async function setUserRole(id, role) {
    setUsersMsg(null);
    try {
      await API.patch(`/api/users/${id}`, { role });
      setUsers(prev => prev.map(u => u.id === id ? { ...u, role } : u));
      setUsersMsg({ ok: true, text: 'Role updated.' });
    } catch (e) {
      // The server's only refusal here is the last-admin demotion
      // (ha_linked is display-only — it never causes a refusal); pass its
      // reason through rather than a generic failure.
      setUsersMsg({ ok: false, text: e.error || 'Refused.' });
    }
  }

  // system_config. The table has had mutable keys and a PATCH endpoint since
  // long before anything called them, so `update_check_interval = 0` — the
  // documented way to stop the controller talking to GitHub (#159) — was
  // reachable only with curl. Loaded on tab open rather than with the panel:
  // it is admin-only, and a read-only account opening Settings would take a
  // 401 for a tab it cannot see.
  const [sys, setSys]           = useState(null);   // stored values, as strings
  const [sysEdit, setSysEdit]   = useState({});     // pending changes only
  const [sysSaving, setSysSaving] = useState(false);
  const [sysMsg, setSysMsg]     = useState(null);   // {ok, text}

  // What to restore when update checks are switched back on. Seeded from the
  // stored value so turning them off and on again does not silently reset a
  // chosen interval to the default.
  const lastInterval = useRef(3600);

  function loadSystem() {
    API.get('/api/system/config')
       .then(c => {
         setSys(c);
         const n = Number(c.update_check_interval);
         if (Number.isFinite(n) && n > 0) lastInterval.current = n;
       })
       .catch(e => setSysMsg({ ok: false, text: e.error || 'Failed to load system settings' }));
  }
  useEffect(() => { if (tab === 'system') loadSystem(); }, [tab]);

  const sysVal = (k, d) => sysEdit[k] ?? sys?.[k] ?? d;
  function setSysVal(k, v) { setSysEdit(p => ({ ...p, [k]: String(v) })); setSysMsg(null); }

  async function saveSystem() {
    setSysSaving(true); setSysMsg(null);
    try {
      // Only the keys actually touched. PATCH is a partial update, so sending
      // the whole table would rewrite settings this screen does not show.
      await API.patch('/api/system/config', sysEdit);
      setSys(s => ({ ...s, ...sysEdit }));
      setSysEdit({});
      setSysMsg({ ok: true, text: 'Saved' });
    } catch(e) {
      setSysMsg({ ok: false, text: e.error || 'Failed to save system settings' });
    }
    setSysSaving(false);
  }

  // Object URLs pin their blob in memory until revoked; the panel closing is
  // the last moment we can still reach this one.
  useEffect(() => () => { if (bundle) URL.revokeObjectURL(bundle.url); }, [bundle]);

  async function collectBundle() {
    setBundling(true); setBundleErr(null);
    if (bundle) URL.revokeObjectURL(bundle.url);
    setBundle(null);
    try {
      // API.blob, not an <a href>: sessions are Bearer-header-only, so a
      // browser-initiated request would 401 (see the note on API.blob).
      const b = await API.blob('/api/support/bundle');
      const now = new Date();
      const p = n => String(n).padStart(2, '0');
      const stamp = `${now.getFullYear()}${p(now.getMonth()+1)}${p(now.getDate())}`
                  + `-${p(now.getHours())}${p(now.getMinutes())}${p(now.getSeconds())}`;
      setBundle({ url: URL.createObjectURL(b), name: `echomuse-support-${stamp}.json`, bytes: b.size });
    } catch(e) {
      setBundleErr(e.error || 'Failed to collect bundle');
    }
    setBundling(false);
  }

  // Edits made while a save is in flight: the save's reply must not mark
  // them saved. Switching the Bluetooth proxy on holds the reply for about a
  // second per Echo while the proxies start, and a change made in that window
  // was shown as saved and never sent (UAT 2026-09-27).
  const editedDuringSave = useRef(false);
  function setConf(k, v) {
    setConfig(c => ({ ...c, [k]: v })); setDirty(true); setSaveMsg(null);
    editedDuringSave.current = true;
  }

  // Inline, non-blocking save feedback — was a browser alert(), which
  // demanded a click to dismiss for what is a routine success message.
  const [saveMsg, setSaveMsg] = useState(null); // {ok, text}

  async function saveGlobalConfig() {
    setSaving(true);
    editedDuringSave.current = false;
    try {
      const res = await API.post('/api/global/config', config);
      const skipped = skippedBySave(globalConfig, config, overrides);
      onGlobalConfigChange(config);
      setDirty(editedDuringSave.current);
      const n = res.pushed_to?.length ?? 0;
      const base = n > 0
        ? `Saved — pushed live to ${n} device${n === 1 ? '' : 's'} on fleet config`
        : 'Saved';
      setSaveMsg({ ok: true, text: skipped.length
        ? `${base}. Not changed on ${echoesPhrase(skipped)}: own settings`
        : base });
    } catch(e) {
      setSaveMsg({ ok: false, text: e.error || 'Failed to save global config' });
    }
    setSaving(false);
  }

  async function changePassword() {
    setPwMsg(null);
    if (newPw !== confirmPw) { setPwMsg({ ok: false, text: 'New passwords do not match' }); return; }
    if (newPw.length < 8)    { setPwMsg({ ok: false, text: 'Password must be at least 8 characters' }); return; }
    setPwSaving(true);
    try {
      await API.post('/api/auth/change-password', { current_password: curPw, new_password: newPw });
      setPwMsg({ ok: true, text: 'Password updated' });
      setCurPw(''); setNewPw(''); setConfirmPw('');
    } catch(e) {
      setPwMsg({ ok: false, text: e.error || 'Failed to change password' });
    }
    setPwSaving(false);
  }

  // Support is admin-only because the endpoint is: the bundle spans the whole
  // fleet, so a tab a non-admin can only be refused by is worse than no tab.
  // System is admin-only because both its endpoints are. Kept separate from
  // Config, which is device config pushed to the fleet — these are settings
  // for the controller process itself and never reach a device.
  const TABS = isAdmin ? ['fleet', 'system', 'users', 'account', 'support'] : ['fleet', 'account'];
  const TAB_LABELS = { fleet: 'Config', system: 'System', users: 'Users', account: 'Account', support: 'Support' };

  return (
    <div style={{ position:'fixed', inset:0, background:'rgba(180,176,168,0.5)', display:'flex', alignItems:'center', justifyContent:'center', zIndex:200, backdropFilter:'blur(8px)' }}
      onClick={e => e.target === e.currentTarget && onClose()}>
      {/* Same fixed frame as the device Detail modal — consistent window
          size across the whole dashboard. */}
      <div className="em-modal" style={{ width:'min(900px,95vw)', height:'min(700px,90vh)', background:'linear-gradient(170deg,var(--raised),var(--surface))', border:'1px solid var(--border)', borderRadius:'var(--radius-dialog)', boxShadow:'0 24px 80px rgba(0,0,0,0.3),0 2px 0 var(--sheen) inset', display:'flex', flexDirection:'column', overflow:'hidden', animation:'fadeIn 0.15s ease' }}>

        {/* Header */}
        <div className="em-modal-head" style={{ background:'linear-gradient(180deg,var(--card),var(--bg))', borderBottom:'1px solid var(--border-hard)', padding:'var(--space-10) var(--space-12) 0', boxShadow:'0 1px 0 var(--sheen) inset' }}>
          <div style={{ display:'flex', alignItems:'center', justifyContent:'space-between', marginBottom:'var(--space-8)' }}>
            <div style={{ fontFamily:"var(--font-sans)", fontSize:'var(--fs-2xl)', color:'var(--text)', fontWeight:600, letterSpacing:'var(--tracking-tight)' }}>Settings</div>
            <CircleButton onClick={onClose} title="Close">×</CircleButton>
          </div>
          <TabBar tabs={TABS} current={tab} onSelect={setTab} label={t => TAB_LABELS[t]} />
        </div>

        {/* Body */}
        <div className="em-modal-body" style={{ overflowY:'auto', padding:'var(--space-12) var(--space-14) var(--space-16)', flex:1 }}>

          {tab === 'fleet' && (
            <>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', marginBottom:'var(--space-10)', lineHeight:1.6 }}>
                Default config applied to all devices unless overridden per-device.
              </div>
              <DeviceConfigForm config={config} onChange={setConf} disabled={false}
                emosFleet={emosFleet} overrides={overrides}/>
              {dirty && (
                <div style={{ display:'flex', gap:'var(--space-5)', marginTop:'var(--space-12)' }}>
                  <Pill accent disabled={saving} onClick={saveGlobalConfig}>{saving ? 'Saving…' : 'Save & push to fleet'}</Pill>
                  <Pill onClick={() => { setConfig({...globalConfig}); setDirty(false); setSaveMsg(null); }}>Revert</Pill>
                </div>
              )}
              {saveMsg && (
                <div style={{ marginTop: 'var(--space-7)', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)',
                  color: saveMsg.ok ? 'var(--ok)' : 'var(--error)' }}>
                  {saveMsg.ok ? '✓ ' : ''}{saveMsg.text}
                </div>
              )}
            </>
          )}

          {tab === 'system' && (
            <div style={{ maxWidth: 560 }}>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', marginBottom:'var(--space-10)', lineHeight:1.6 }}>
                Settings for this controller. Nothing here is pushed to a device.
              </div>

              {!sys && !sysMsg && <div className="help">Loading…</div>}

              {sys && (() => {
                const secs     = Number(sysVal('update_check_interval', '3600'));
                const checksOn = Number.isFinite(secs) && secs > 0;
                const hours    = checksOn ? Math.max(1, Math.round(secs / 3600)) : 0;
                return (
                  <>
                    <div className="em-panel em-panel--stacked">
                      <div className="em-label" style={{ marginBottom:'var(--space-7)' }}>Updates</div>
                      <Toggle
                        label="Check GitHub for updates"
                        value={checksOn}
                        onChange={on => setSysVal('update_check_interval',
                                                  on ? lastInterval.current : 0)}/>
                      {checksOn ? (
                        <NumberField
                          label="How often" unit="hours" value={hours} min={1} max={168}
                          sub="How long the controller waits between polls. Firmware, emOS and controller releases are all read in one request."
                          onChange={h => { lastInterval.current = h * 3600;
                                           setSysVal('update_check_interval', h * 3600); }}/>
                      ) : (
                        <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', lineHeight:1.6 }}>
                          The controller makes no background connection to GitHub, and no
                          release information is shown. &quot;Check now&quot; on a device&apos;s
                          Updates tab still works.
                        </div>
                      )}
                    </div>

                    <div className="em-panel em-panel--stacked">
                      <div className="em-label" style={{ marginBottom:'var(--space-7)' }}>Devices</div>
                      <Select
                        label="New device approval"
                        value={sysVal('device_approval', 'strict')}
                        sub="Strict holds an unknown device as pending until you approve it. Auto approves anything that connects."
                        options={[
                          { value: 'strict', label: 'Approve by hand' },
                          { value: 'auto',   label: 'Approve automatically' },
                        ]}
                        onChange={v => setSysVal('device_approval', v)}/>
                    </div>

                    <div className="em-panel em-panel--stacked">
                      <div className="em-label" style={{ marginBottom:'var(--space-7)' }}>Sessions</div>
                      <NumberField
                        label="Sign-in expiry" unit="days" min={1} max={365}
                        value={Number(sysVal('session_expiry_days', '30')) || 30}
                        sub="How long a dashboard sign-in lasts. Existing sessions keep the expiry they were issued with."
                        onChange={v => setSysVal('session_expiry_days', v)}/>
                    </div>

                    <div className="em-panel em-panel--stacked">
                      <div className="em-label" style={{ marginBottom:'var(--space-7)' }}>Release source</div>
                      <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--text2)', marginBottom:'var(--space-3)' }}>
                        GitHub repository
                      </div>
                      <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', lineHeight:1.6, marginBottom:'var(--space-4)' }}>
                        Where firmware and emOS releases are fetched from. Change this only if
                        you run a fork.
                      </div>
                      <input type="text" autoComplete="off" spellCheck="false"
                        aria-label="GitHub repository"
                        value={sysVal('github_repo', 'wilbowes/EchoMuse')}
                        onChange={e => setSysVal('github_repo', e.target.value)}
                        className="em-inset"
                        style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', width:'100%',
                                 boxSizing:'border-box', color:'var(--text)',
                                 border:'1px solid var(--field-line)' }}/>
                    </div>

                    {Object.keys(sysEdit).length > 0 && (
                      <div style={{ display:'flex', gap:'var(--space-5)' }}>
                        <Pill accent disabled={sysSaving} onClick={saveSystem}>
                          {sysSaving ? 'Saving…' : 'Save'}
                        </Pill>
                        <Pill onClick={() => { setSysEdit({}); setSysMsg(null); }}>Revert</Pill>
                      </div>
                    )}
                  </>
                );
              })()}

              {sysMsg && (
                <div style={{ marginTop: 'var(--space-7)', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)',
                  color: sysMsg.ok ? 'var(--ok)' : 'var(--error)' }}>
                  {sysMsg.ok ? '✓ ' : ''}{sysMsg.text}
                </div>
              )}
            </div>
          )}

          {tab === 'users' && (
            <div style={{ maxWidth: 640 }}>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', marginBottom:'var(--space-10)', lineHeight:1.6 }}>
                Admins approve devices, change config and can open a root shell to any device.
                Read-only accounts see status only. An account with an HA badge gets its sign-in
                from Home Assistant; its ROLE is still set here and never overwritten by a login.
                An account marked SSO signs in through your identity provider and its role follows
                its group membership there, so it is changed in the provider, not here.
                The last admin cannot be demoted.
              </div>
              {(users || []).map(u => (
                <div key={u.id} style={{ display:'flex', alignItems:'center', gap:'var(--space-6)',
                     padding:'var(--space-5) 0', borderBottom:'1px solid var(--border)' }}>
                  <div style={{ flex:1 }}>
                    <div style={{ fontFamily:"var(--font-sans)", fontSize:'var(--fs-lg)' }}>{u.username}</div>
                    <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)' }}>
                      {u.role}{u.ha_linked ? ' · HA-linked' : ''}{u.oidc_linked ? ' · SSO · role from group' : ''}
                    </div>
                  </div>
                  {u.oidc_linked
                    ? null
                    : u.role === 'admin'
                      ? <Pill onClick={() => setUserRole(u.id, 'readonly')}>Demote to read-only</Pill>
                      : <Pill accent onClick={() => setUserRole(u.id, 'admin')}>Promote to admin</Pill>}
                </div>
              ))}
              {!users && !usersMsg && <div className="help">Loading…</div>}
              {usersMsg && (
                <div style={{ marginTop: 'var(--space-7)', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-md)',
                  color: usersMsg.ok ? 'var(--ok)' : 'var(--error)' }}>
                  {usersMsg.ok ? '✓ ' : ''}{usersMsg.text}
                </div>
              )}
            </div>
          )}

          {tab === 'account' && (
            <div style={{ maxWidth: 360 }}>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)', textTransform:'uppercase', letterSpacing:'var(--tracking-heading)', marginBottom:'var(--space-10)' }}>Change Password · {username}</div>
              {[
                ['Current password', curPw, setCurPw, 'current-password'],
                ['New password',     newPw, setNewPw, 'new-password'],
                ['Confirm new',      confirmPw, setConfirmPw, 'new-password'],
              ].map(([label, val, setter, purpose]) => (
                <div key={label} style={{ marginBottom:'var(--space-8)' }}>
                  <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--text2)', marginBottom:'var(--space-3)' }}>{label}</div>
                  <input type="password" value={val} onChange={e => setter(e.target.value)}
                    aria-label={label} autoComplete={purpose}
                    className="em-inset em-input" style={{ width:'100%' }}/>
                </div>
              ))}
              {pwMsg && (
                <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color: pwMsg.ok ? 'var(--ok)' : 'var(--error)', marginBottom:'var(--space-6)' }}>
                  {pwMsg.text}
                </div>
              )}
              <Pill accent disabled={pwSaving || !curPw || !newPw || !confirmPw} onClick={changePassword}>
                {pwSaving ? 'Updating…' : 'Update password'}
              </Pill>
            </div>
          )}

          {tab === 'support' && (
            <div style={{ maxWidth: 520 }}>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)', marginBottom:'var(--space-10)', lineHeight:1.6 }}>
                A single file describing the fleet's state, to attach to a GitHub issue.
              </div>

              <div className="em-panel em-panel--stacked">
                <div className="em-label" style={{ marginBottom:'var(--space-5)' }}>What it contains</div>
                <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--text2)', lineHeight:1.7 }}>
                  Controller and firmware versions, device capabilities, config,
                  and the last 24 hours of turns, metrics and logs.
                </div>
                <div className="em-label" style={{ margin:'var(--space-8) 0 var(--space-5)' }}>What it never contains</div>
                <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--text2)', lineHeight:1.7 }}>
                  Transcripts or recordings, device names, Wi-Fi networks,
                  addresses, tokens or passwords. Fields are allowlisted, so
                  anything new is left out until it is added deliberately.
                </div>
              </div>

              <div style={{ display:'flex', gap:'var(--space-5)', alignItems:'center' }}>
                <Pill accent disabled={bundling} onClick={collectBundle}>
                  {bundling ? 'Collecting…' : bundle ? 'Collect again' : 'Collect bundle'}
                </Pill>
                {bundle && (
                  <a href={bundle.url} download={bundle.name} className="em-pill em-pill--accent"
                     style={{ textDecoration:'none' }}>
                    Download {(bundle.bytes / 1024).toFixed(0)} KB
                  </a>
                )}
              </div>

              {bundleErr && (
                <div style={{ marginTop:'var(--space-7)', fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--error)' }}>
                  {bundleErr}
                </div>
              )}
              {bundle && (
                <div style={{ marginTop:'var(--space-7)', fontFamily:"var(--font-mono)", fontSize:'var(--fs-md)', color:'var(--muted)', lineHeight:1.6 }}>
                  Worth opening before you post it — it is plain JSON.
                </div>
              )}
            </div>
          )}

        </div>
      </div>
    </div>
  );
}


function App() {
  const [token, setToken] = useState(() => localStorage.getItem('em_token'));
  const [role, setRole] = useState(() => localStorage.getItem('em_role'));
  // How this session was obtained — 'ingress' when Home Assistant
  // authenticated us, otherwise a password. Set by the landing page.
  const authVia = localStorage.getItem('em_auth_via');
  const [devices, setDevices] = useState([]);
  const [selected, setSelected] = useState(null);
  const [release, setRelease] = useState(null);
  const [ctrlRelease, setCtrlRelease] = useState(null);
  const [ctrlNotesOpen, setCtrlNotesOpen] = useState(false);
  const [checkingRelease, setCheckingRelease] = useState(false);
  const [status, setStatus] = useState(null);
  // Latched, never cleared: a controller that is updated twice while this tab
  // is open is still one stale tab, and a prompt that flickered off would be
  // read as having fixed itself.
  const [staleBundle, setStaleBundle] = useState(false);
  const [loadError, setLoadError] = useState(null);
  const [showWizard, setShowWizard] = useState(false);
  const [showDeployAll, setShowDeployAll] = useState(false);
  // Fleet deploy runs entirely server-side (per-device background tasks), so
  // it outlives the modal. deployState persists {version, started, skipped}
  // at the App level so you can close the modal and reopen it (via the header
  // pill) to see live progress — the per-device rows read from `devices`,
  // which the events WebSocket keeps fresh. null = no deploy tracked.
  const [deployState, setDeployState] = useState(null);
  const [showSettings, setShowSettings] = useState(false);
  const [globalConfig, setGlobalConfig] = useState(null);
  const wsRef = useRef(null);

  const isAdmin = role === 'admin';

  function handleLogout() {
    API.post('/api/auth/logout', {}).catch(() => {});
    API.token = null;
    localStorage.removeItem('em_token');
    localStorage.removeItem('em_role');
    localStorage.removeItem('em_auth_via');
    // The landing page owns sign-in — green-ring login form.
    location.replace('.');
  }

  // Restore token on mount, and give API somewhere to send a dead session.
  // handleLogout only clears storage and navigates, so binding the first
  // render's copy is safe.
  useEffect(() => {
    if (token) API.token = token;
    API.onUnauthorized = handleLogout;
  }, []);

  // Reconcile the cached role against the server's.
  //
  // `role` seeds from localStorage, written once at sign-in, and nothing used
  // to re-read it — so a role that changed server-side never reached the UI.
  // That is not an edge case: it is what every PATCH /api/users/{id}
  // promotion looks like to the promoted person, who stays read-only until
  // they happen to sign out. Under ingress there is deliberately no Sign out
  // at all, so the stale value had nothing to clear it and correcting the
  // database by hand still left the panel read-only (#235).
  //
  // The symptom is precise and confusing: the SERVER accepts the writes, so
  // saving config works, while the UI hides every admin-only control. It
  // reads as half-broken rather than as stale state.
  //
  // /api/auth/me is the authority and it is already there. A failure is
  // deliberately ignored — the periodic loads below surface a dead session,
  // and a transient blip must not silently demote a working dashboard.
  useEffect(() => {
    if (!token) return;
    API.get('/api/auth/me').then(me => {
      if (!me || !me.role || me.role === role) return;
      setRole(me.role);
      localStorage.setItem('em_role', me.role);
    }).catch(() => {});
  }, [token]);

  // Load initial data
  useEffect(() => {
    if (!token) return;
    Promise.all([
      API.get('/api/devices'),
      API.get('/api/system/status'),
      API.get('/api/releases/latest').catch(() => null),
      API.get('/api/global/config').catch(() => null),
      API.get('/api/releases/controller').catch(() => null),
    ]).then(([devs, stat, rel, gcfg, ctrl]) => {
      setDevices(devs);
      setStatus(stat);
      setRelease(rel);
      setCtrlRelease(ctrl);
      if (gcfg) setGlobalConfig(gcfg);
    }).catch(e => {
      if (e.code === 'not_authenticated') { handleLogout(); }
      else setLoadError(e.error || 'Failed to load');
    });
  }, [token]);

  // Live events WebSocket
  useEffect(() => {
    if (!token) return;
    const ws = new WebSocket(ingressWebSocketUrl(`/api/events?token=${token}`));
    wsRef.current = ws;

    ws.onmessage = e => {
      const msg = JSON.parse(e.data);
      switch(msg.type) {
        case 'snapshot':
          setDevices(msg.devices);
          break;
        case 'device_update':
          // Merge partial state directly — no API round trip needed
          if (msg.state) {
            setDevices(prev => prev.map(d =>
              d.device_id === msg.device_id ? { ...d, ...msg.state } : d
            ));
          }
          break;
        case 'device_log':
          _emitDeviceLog(msg.device_id, msg.entry);
          break;
        case 'device_connected':
          setDevices(prev => prev.map(d =>
            d.device_id === msg.device_id ? { ...d, connected: true } : d
          ));
          break;
        case 'device_disconnected':
          console.log('[ws] device_disconnected:', msg.device_id);
          setDevices(prev => prev.map(d =>
            d.device_id === msg.device_id
              ? { ...d, connected: false, speaking: false, listening: false, thinking: false }
              : d
          ));
          break;
        case 'device_updated':
        case 'device_rolled_back':
        case 'device_update_failed':
        case 'device_approved':
          // Full refresh for structural changes
          API.get('/api/devices').then(setDevices).catch(() => {});
          break;
        case 'controller_update':
          // The controller polls GitHub hourly; a dashboard left open should
          // learn about a new controller without a reload.
          setCtrlRelease(msg);
          break;
        case 'device_pending':
        case 'device_pair_request':
          API.get('/api/devices').then(setDevices).catch(() => {});
          break;
        case 'device_deleted':
          setDevices(prev => prev.filter(d => d.device_id !== msg.device_id));
          break;
      }
    };

    ws.onclose = () => {
      // Reconnect after 5s
      setTimeout(() => {
        if (token) setToken(t => t); // trigger re-run
      }, 5000);
    };

    // Polling fallback — catches anything the WebSocket misses.
    //
    // The catch stays broad: a blip must not tear the dashboard down. A dead
    // session is not a blip, and it is not handled here — API.unauthorized()
    // has already fired by the time this runs. Before that existed, this line
    // was where an expired session went to be forgotten, five seconds at a
    // time, indefinitely.
    const poll = setInterval(() => {
      API.get('/api/devices').then(setDevices).catch(() => {});
    }, 5000);

    // Staleness is checked on its own, much slower, timer. It rides no
    // existing poll because /api/system/status gathers process and disk
    // stats, and a controller update happens on the order of weeks — asking
    // every five seconds would spend real work answering a question whose
    // answer almost never changes.
    //
    // setStatus is deliberately NOT called here. The header's version must
    // keep naming the controller this page was LOADED against, or the stale
    // indicator contradicts itself: a fresh version beside a reload prompt
    // reads as a bug in the prompt. Only the comparison is updated.
    const stale = setInterval(() => {
      API.get('/api/system/status')
        .then(st => {
          if (st?.bundle_version && LOADED_BUNDLE &&
              st.bundle_version !== LOADED_BUNDLE) setStaleBundle(true);
        })
        .catch(() => {});
    }, 60000);

    return () => {
      ws.close();
      clearInterval(poll);
      clearInterval(stale);
    };

  }, [token]);

  // No session (direct visit, expired token, logged out) — the landing
  // page owns auth: it validates any stored token and shows the right
  // form (login vs first-run setup).
  if (!token) { location.replace('.'); return null; }

  const online   = devices.filter(d => d.connected).length;
  const approved = devices.filter(d => d.approved);
  // Connected at least once: a row the wizard made for a device that has not
  // yet dialled in is not asking for anything (#453).
  const pending  = devices.filter(d => !d.approved && d.last_seen != null);
  const updates  = approved.filter(d => d.firmware_update).length;
  const active   = approved.filter(d => d.speaking || d.listening || d.thinking).length;

  const selectedDevice = selected ? devices.find(d => d.device_id === selected) : null;

  return (
    <main className="em-page" style={{ minHeight: '100vh', padding: 'var(--space-16) var(--space-18) var(--space-30)' }}>

      {/* Header */}
      <div className="em-header" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-end', marginBottom: 'var(--space-18)' }}>
        <div style={{ display: 'flex', alignItems: 'baseline', gap: 'var(--space-7)' }}>
          <h1 style={{ fontFamily: "var(--font-sans)", fontSize: 'var(--fs-3xl)', color: 'var(--text)', fontWeight: 600, letterSpacing: 'var(--tracking-tight)' }}>EchoMuse</h1>
          <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)', letterSpacing: 'var(--tracking-label)', textTransform: 'uppercase' }}>Device Management</div>
          {status?.controller_version && (
            /* Deliberately IN PLACE of the version rather than a banner beside
               it: this is the element that was lying, so it is the element
               that should say so, and it costs no vertical space. */
            staleBundle ? (
              <button onClick={() => location.reload()}
                title={`This page is running an older build than the controller (${status.controller_version}). Reload to update.`}
                style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--warn)',
                         background: 'none', border: '1px solid var(--warn)', borderRadius: 'var(--radius-sm)',
                         padding: 'var(--space-1) var(--space-3)', cursor: 'pointer' }}>
                {status.controller_version} · reload
              </button>
            ) : (
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)' }}>{status.controller_version}</div>
            )
          )}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-6)' }}>
          <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-sm)', color: 'var(--muted)' }}>{role}</div>
          <ThemeToggle/>
          <IconButton onClick={() => setShowSettings(true)} label="Settings">⚙</IconButton>
          {/* No sign-out on a Home Assistant session: HA owns it, so signing
              out would land on the landing page and be re-authenticated
              immediately — a button that visibly does nothing. Keyed on how
              this session was obtained, not on whether the page is under
              ingress: someone who fell back to the password form (Supervisor
              forwarded no user) can and should still sign out. */}
          {authVia !== 'ingress' && (
            <IconButton onClick={handleLogout} label="Sign out" danger><SignOutIcon/></IconButton>
          )}
        </div>
      </div>


      {/* Controller update notice.
          Rendered ONLY when a newer controller-v* tag exists, so it is an
          alert rather than permanent chrome — a panel that is always present
          stops being read.

          There is deliberately no update button. The controller is a
          container the user owns and updates with their own docker tooling;
          an in-app "update" would have to restart the process serving the
          page, mid-request, with no way to report the outcome. So this shows
          the version, what changed, and the exact command — everything needed
          to decide — and leaves the doing to them. */}
      {ctrlRelease?.available && ctrlRelease?.version && (
        <div className="em-ctrl-update" style={{
          background: 'var(--notice-bg)',
          border: '1px solid var(--notice-line)', borderRadius: 'var(--radius-lg)',
          padding: 'var(--space-7) var(--space-9)', marginBottom: 'var(--space-12)',
        }}>
          <div style={{ display:'flex', alignItems:'center', gap:'var(--space-6)', flexWrap:'wrap' }}>
            <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-2xs)', color:'var(--warn)',
                           textTransform:'uppercase', letterSpacing:'var(--tracking-heading)' }}>
              Controller update
            </span>
            <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-lg)', color:'var(--warn)' }}>
              {ctrlRelease.version}
            </span>
            <span style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--muted)' }}>
              running {ctrlRelease.current || status?.controller_version || '—'}
            </span>
            {ctrlRelease.notes && (
              <span {...asButton(() => setCtrlNotesOpen(o => !o), { expanded: ctrlNotesOpen })} style={{
                fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                cursor:'pointer', userSelect:'none', marginLeft:'auto',
                textTransform:'uppercase', letterSpacing:'var(--tracking-heading)',
              }}>
                {ctrlNotesOpen ? '▾' : '▸'} What&apos;s in it
              </span>
            )}
          </div>
          {ctrlNotesOpen && (
            <div style={{ marginTop:'var(--space-6)', borderTop:'1px solid rgba(255,255,255,0.06)', paddingTop:'var(--space-6)' }}>
              <pre style={{
                fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', lineHeight:1.65,
                color:'var(--text2)', whiteSpace:'pre-wrap', wordBreak:'break-word',
                margin:0, maxHeight:320, overflowY:'auto',
              }}>{ctrlRelease.notes}</pre>
              <div style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                            marginTop:'var(--space-7)', lineHeight:1.6 }}>
                Update it yourself, from wherever your compose file lives:
              </div>
              <pre style={{
                fontFamily:"var(--font-mono)", fontSize:'var(--fs-sm)', color:'var(--lcd-green)',
                background:'rgba(0,0,0,0.35)', border:'1px solid rgba(0,0,0,0.5)',
                borderRadius:'var(--radius-md)', padding:'var(--space-5) var(--space-6)', margin:'var(--space-4) 0 0', overflowX:'auto',
              }}>docker compose pull &amp;&amp; docker compose up -d</pre>
              {ctrlRelease.release_url && (
                <a href={ctrlRelease.release_url} target="_blank" rel="noreferrer"
                   style={{ fontFamily:"var(--font-mono)", fontSize:'var(--fs-xs)', color:'var(--muted)',
                            display:'inline-block', marginTop:'var(--space-5)' }}>
                  View tag on GitHub →
                </a>
              )}
            </div>
          )}
        </div>
      )}

      {/* Privacy, in one line (docs/listening.md) — from what each Echo
          reports, never from configuration alone. */}
      {listenFleetText(devices) && (
        <div className="em-label" style={{ marginBottom: 'var(--space-5)', color: 'var(--muted)' }}>
          {listenFleetText(devices)}
        </div>
      )}

      {/* Summary */}
      <div className="em-summary" style={{ display: 'flex', gap: 'var(--space-5)', marginBottom: 'var(--space-18)' }}>
        {[
          ['Online', `${online}/${approved.length}`, online === approved.length ? 'var(--ok)' : 'var(--warn)'],
          ['Active', active, active > 0 ? 'var(--accent)' : 'var(--muted)'],
          ['Updates', updates, updates > 0 ? 'var(--warn)' : 'var(--muted)'],
          ['Pending', pending.length, pending.length > 0 ? 'var(--accent-hi)' : 'var(--muted)'],
        ].map(([label, val, c]) => (
          <div key={label} className="em-inset" style={{ flex: 1 }}>
            <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xs)', color: 'var(--lcd-dim)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-3)' }}>{label}</div>
            <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xl)', color: c, lineHeight: 1, textShadow: `0 0 12px color-mix(in srgb, ${c} 40%, transparent)` }}>{val}</div>
          </div>
        ))}
        {release && (
          <div className="em-summary-release em-inset" style={{ flex: 2, display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
            <div>
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-2xs)', color: 'var(--lcd-dim)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-3)' }}>Latest Release</div>
              <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xl)', color: 'var(--lcd-green)', lineHeight: 1 }}>{release.version}</div>
            </div>
            {/* Actions as ONE flex child, not three.
                space-between distributes across every child it has, so with
                the version block, the check button and the deploy button all
                as siblings it spread them evenly over a double-width panel —
                the buttons ended up marooned in the middle. Grouping them
                leaves two children: version left, actions right. */}
            <div style={{ display: 'flex', alignItems: 'center', gap: 'var(--space-3)', flexShrink: 0 }}>
            {isAdmin && (
              <IconButton accent busy={checkingRelease}
                label={checkingRelease ? 'Checking for updates…' : 'Check for updates'}
                onClick={async () => {
                setCheckingRelease(true);
                try {
                  // Same force-check route used by the Updates tab and
                  // wizard (POST /api/releases/check) — bypasses the
                  // cache so this is a genuine live GitHub check, not
                  // just re-reading whatever was last polled.
                  const rel = await API.post('/api/releases/check', {});
                  setRelease(rel);
                } catch(e) {
                  alert(e.error || 'Release check failed');
                }
                setCheckingRelease(false);
              }}><RefreshIcon/></IconButton>
            )}
            {isAdmin && (() => {
              const byId = Object.fromEntries(devices.map(d => [d.device_id, d]));
              const started = deployState ? (deployState.started || []) : [];
              const done = started.filter(id => {
                const d = byId[id];
                return d && d.connected && d.firmware_ver === deployState.version;
              }).length;
              // Failures are terminal too — otherwise one aborted update
              // pinned the pill at "Deploying…" until the page was reloaded.
              const failed = started.filter(id => {
                const d = byId[id];
                return d && d.update_error &&
                  !(d.connected && d.firmware_ver === deployState.version);
              }).length;
              const complete = started.length > 0 && done + failed === started.length;
              // While a deploy is in flight the progress pill replaces the
              // Deploy all button — both open the same modal, and offering a
              // second deploy mid-run reads as a broken control. The button
              // returns once the fleet is done (next release needs it).
              const inFlight = deployState && !complete;
              return (<>
                {release && !inFlight && (
                  <IconButton accent onClick={() => setShowDeployAll(true)}
                              label="Deploy latest firmware to all devices"><DeployIcon/></IconButton>
                )}
                {deployState && (
                  <Pill small onClick={() => setShowDeployAll(true)}>
                    {complete
                      ? (failed > 0
                          ? `⚠ ${deployState.version}: ${done} ok, ${failed} failed`
                          : `✓ Fleet on ${deployState.version}`)
                      : `Deploying ${deployState.version} — ${done}/${started.length}`}
                  </Pill>
                )}
              </>);
            })()}
            </div>
          </div>
        )}
      </div>

      {/* Pending devices */}
      {pending.length > 0 && (
        <>
          <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--accent)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-7)' }}>
            Pending Approval · {pending.length}
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill,minmax(190px,1fr))', gap: 'var(--space-6)', marginBottom: 'var(--space-18)' }}>
            {pending.map(d => <Card key={d.device_id} device={d} onClick={() => setSelected(d.device_id)}/>)}
          </div>
        </>
      )}

      {/* Device grid */}
      {(approved.length > 0 || isAdmin) && (
        <>
          {approved.length > 0 && (
            <div style={{ fontFamily: "var(--font-mono)", fontSize: 'var(--fs-xs)', color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: 'var(--tracking-heading)', marginBottom: 'var(--space-7)' }}>
              Devices · {approved.length}
            </div>
          )}
          {/* gridAutoRows:1fr equalises every row to the tallest item, so the
              provisioning tile is the same size as a device card instead of
              collapsing to its own content when it wraps onto a row alone.
              A matching height rather than a matching magic number — the card
              can gain a row without this drifting. */}
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill,minmax(190px,1fr))', gridAutoRows: '1fr', gap: 'var(--space-6)', marginBottom: 'var(--space-24)' }}>
            {approved.map(d => <Card key={d.device_id} device={d} onClick={() => setSelected(d.device_id)}/>)}
            {isAdmin && <AddDeviceTile onClick={() => setShowWizard(true)}/>}
          </div>
        </>
      )}

      {devices.length === 0 && !loadError && !isAdmin && (
        <div style={{ textAlign: 'center', padding: 'var(--space-30) 0', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--muted)' }}>
          No devices yet — power on an EchoMuse device to see it appear here
        </div>
      )}

      {loadError && (
        <div style={{ textAlign: 'center', padding: 'var(--space-30) 0', fontFamily: "var(--font-mono)", fontSize: 'var(--fs-base)', color: 'var(--error)' }}>{loadError}</div>
      )}

      {/* Provisioning wizard */}
      {showWizard && (
        <ProvisionWizard token={token} onClose={() => setShowWizard(false)} knownDevices={devices}/>
      )}

      {/* Fleet-wide OTA — the deploy itself is server-side; this modal is
          just the view, backed by App-level deployState so it survives close. */}
      {showDeployAll && (
        <DeployAllModal
          release={release}
          devices={devices}
          deployState={deployState}
          onStarted={setDeployState}
          onDismiss={() => setDeployState(null)}
          onClose={() => setShowDeployAll(false)}
        />
      )}

      {/* Settings panel */}
      {showSettings && globalConfig && (
        <SettingsPanel
          globalConfig={globalConfig}
          onGlobalConfigChange={setGlobalConfig}
          /* Disable the console password only when every device has
             POSITIVELY reported Android. An empty list means nothing has ever
             said, which is not the same answer — see em_db.fleet_base_os. */
          emosFleet={!status?.fleet_base_os?.length
                     || status.fleet_base_os.includes('emos')}
          devices={devices}
          onClose={() => setShowSettings(false)}
          username={role}
          isAdmin={isAdmin}
        />
      )}

      {/* Detail modal */}
      {selectedDevice && (
        <Detail
          device={selectedDevice}
          token={token}
          onClose={() => setSelected(null)}
          onApprove={() => API.get('/api/devices').then(setDevices).catch(() => {})}
          isAdmin={isAdmin}
          globalConfig={globalConfig}
          onDeviceConfigChange={(device_id, patch) =>
            setDevices(prev => prev.map(d =>
              d.device_id === device_id ? { ...d, ...patch } : d
            ))
          }
        />
      )}
    </main>
  );
}

ReactDOM.createRoot(document.getElementById('root')).render(<App/>);
