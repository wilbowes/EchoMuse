// The fake Echo, page side. Injected by shoot.mjs with addInitScript, so it
// exists before dashboard.js runs. Test-only: nothing in the dashboard
// knows it is here.
//
// THE LAYER. The wizard's own ADB client (_ADB in dashboard.jsx) is real; what
// is replaced is the library it loads from esm.sh — @yume-chan/adb 2.1.0 and
// its WebUSB and credential modules. shoot.mjs answers those three URLs with
// adb_module.mjs, which calls into window.__emFakeEcho below. Faking lower, at
// navigator.usb with an ADB packet responder, would put the real library in
// the loop but make every docs build fetch it from esm.sh and depend on its
// USB internals; the surface the wizard uses (requestDevice, authenticate,
// banner, subprocess.noneProtocol.spawn) is five names, pinned by version in
// the URL, and a version bump changes the URL, which the route refuses loudly.
//
// navigator.usb is replaced too, but only so the wizard's pre-flight
// (webUsbBlocked) and its disconnect listener have something to talk to.
// navigator.serial is a real fake: the emOS console steps write lines to it
// and read the device's answers back.
//
// Every command goes to the bridge (fake_echo/device.py), which runs it in a
// busybox shell chrooted into a fake TWRP or emOS filesystem.
(cfg => {
  if (!cfg || !cfg.bridge) return;
  // A page that is not a secure context has neither API in a real browser,
  // which is the state the wizard's "USB is blocked" panel is for.
  if (!window.isSecureContext) return;
  const enc = new TextEncoder(), dec = new TextDecoder();
  const b64 = u8 => { let s = ''; for (let i = 0; i < u8.length; i += 0x8000) s += String.fromCharCode(...u8.subarray(i, i + 0x8000)); return btoa(s); };
  const unb64 = s => Uint8Array.from(atob(s), c => c.charCodeAt(0));
  const concat = parts => { const n = parts.reduce((a, p) => a + p.length, 0); const o = new Uint8Array(n); let k = 0; for (const p of parts) { o.set(p, k); k += p.length; } return o; };

  // One command at a time, in the order they were started, as a single adbd
  // connection would see them. A push does not wait for its own output, so
  // without this the next command could overtake it.
  let queue = Promise.resolve();
  const call = (path, body) => {
    const p = queue.then(async () => {
      const r = await fetch(cfg.bridge + path, { method: 'POST', body: JSON.stringify(body),
        headers: { 'Content-Type': 'application/json' } });
      if (!r.ok) throw new Error(`fake Echo bridge ${path}: HTTP ${r.status}`);
      const j = await r.json();
      return { out: unb64(j.out), rc: j.rc };
    });
    queue = p.catch(() => {});
    return p;
  };

  const usb = new EventTarget();
  usb.getDevices = async () => [];
  usb.requestDevice = async () => { throw new DOMException('fake WebUSB: use the ADB fake', 'NotFoundError'); };
  Object.defineProperty(Navigator.prototype, 'usb', { get: () => usb, configurable: true });

  const F = window.__emFakeEcho = {
    commands: [],
    // AdbDaemonWebUsbDeviceManager.BROWSER.requestDevice(): the USB picker,
    // which a real browser draws and headless cannot. The Echo in TWRP is
    // named "Echo" in the picker (wizard step text).
    requestDevice: async () => ({
      serial: cfg.serial, name: 'Echo',
      connect: async () => ({ fake: true }),
    }),
    // AdbDaemonTransport.authenticate(): TWRP accepts any key.
    transport: async () => ({ product: 'omni_biscuit', close: async () => {} }),
    // Adb.subprocess.noneProtocol.spawn(cmd): output is a stream the caller
    // drains; stdin a stream push() writes. The command runs on whichever
    // comes first, the first read of output or the close of stdin, so a
    // `cat > file` gets its bytes and a plain command gets none.
    spawn: async cmd => {
      F.commands.push(cmd);
      const parts = [];
      let ran = null;
      const run = data => (ran ??= call('/adb', { cmd, stdin: data ? b64(data) : '' }));
      const output = new ReadableStream({
        async pull(ctl) {
          const r = await run(null);
          if (r.out.length) ctl.enqueue(r.out);
          ctl.close();
        },
      }, { highWaterMark: 0 });
      const stdin = new WritableStream({
        write(chunk) { parts.push(new Uint8Array(chunk)); },
        async close() { await run(concat(parts)); },
      });
      return { output, stdin, exited: Promise.resolve(0), kill: async () => {} };
    },
  };

  // Web Serial: the emOS console. Lines written are run one at a time; what
  // the device prints comes back on readable. No echo, as after `stty -echo`.
  let serialCtl = null, pending = '', squeue = Promise.resolve();
  const port = {
    getInfo: () => ({ usbVendorId: 0x1d6b, usbProductId: 0x0104 }),
    open: async () => {},
    close: async () => {},
    readable: new ReadableStream({ start(c) { serialCtl = c; } }),
    writable: new WritableStream({
      write(chunk) {
        pending += dec.decode(chunk);
        let i;
        while ((i = pending.indexOf('\n')) >= 0) {
          const line = pending.slice(0, i); pending = pending.slice(i + 1);
          F.commands.push(`serial: ${line}`);
          squeue = squeue.then(async () => {
            const r = await call('/serial', { line });
            serialCtl.enqueue(r.out.length ? r.out : enc.encode(''));
          }).catch(e => serialCtl.enqueue(enc.encode(`fake serial: ${e.message}\n`)));
        }
      },
    }),
  };
  const serial = new EventTarget();
  serial.requestPort = async () => port;
  serial.getPorts = async () => [port];
  Object.defineProperty(Navigator.prototype, 'serial', { get: () => serial, configurable: true });
})(window.__EM_FAKE_ECHO_CFG);
