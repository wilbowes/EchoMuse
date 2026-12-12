// Served by shoot.mjs in place of the three esm.sh modules the wizard loads
// (@yume-chan/adb, adb-daemon-webusb, adb-credential-web, all 2.1.0): the
// names dashboard.jsx's _ADB._load reads, and nothing else. The behaviour is
// in page_fake.js (window.__emFakeEcho).
const F = () => {
  if (!globalThis.__emFakeEcho) throw new Error('fake Echo not installed (page_fake.js)');
  return globalThis.__emFakeEcho;
};

export class AdbDaemonWebUsbDeviceManager {
  static BROWSER = { requestDevice: () => F().requestDevice() };
}

export const AdbDaemonTransport = {
  authenticate: async ({ serial }) => F().transport(serial),
};

export class Adb {
  constructor(transport) {
    this.transport = transport;
    this.banner = { product: transport.product };
    this.subprocess = { noneProtocol: { spawn: cmd => F().spawn(cmd) } };
  }
}

export const ADB_DEFAULT_AUTHENTICATORS = [];

export default class AdbWebCredentialStore {
  constructor(name) { this.name = name; }
  async *iterateKeys() {}
  async generateKey() { return new Uint8Array(0); }
}
