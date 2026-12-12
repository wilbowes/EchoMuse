// Tests for the wizard's USB pickers in dashboard.jsx (#1346):
// serialPickerOptions (step 7's Web Serial filter) and usbClaimHint (steps
// 1-2's WebUSB claim failure).
//
//     node controller/tests/wizard_pickers.test.mjs
//
// Source extraction rather than import, as boot_target.test.mjs explains.
// The filter's IDs are checked against emos/init/init.c, which sets them: if
// either moves alone, the picker shows nothing and the operator is stuck at
// the step where the Echo has just rebooted.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";
import assert from "assert/strict";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");
const init = readFileSync(join(HERE, "..", "..", "emos", "init", "init.c"), "utf8");

function liftFunction(name) {
  const start = src.indexOf(`function ${name}(`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}()`);
  let depth = 0;
  let i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(start, i + 1);
}
const ids = src.match(/^const EMOS_CONSOLE_USB = .*;$/m);
if (!ids) throw new Error("dashboard.jsx no longer defines EMOS_CONSOLE_USB");
const { EMOS_CONSOLE_USB, serialPickerOptions, usbClaimHint } = await import(
  "data:text/javascript;base64," + Buffer.from(
    ids[0] + "\n" + liftFunction("serialPickerOptions") + "\n" + liftFunction("usbClaimHint")
    + "\nexport { EMOS_CONSOLE_USB, serialPickerOptions, usbClaimHint };"
  ).toString("base64"));

let n = 0;
const t = (name, fn) => { fn(); n++; };

t("the filter's IDs are the ones emOS's init gives its console", () => {
  const vid = init.match(/usbwr\("idVendor", "([0-9a-fA-F]{4})"\)/);
  const pid = init.match(/usbwr\("idProduct", "([0-9a-fA-F]{4})"\)/);
  assert.ok(vid && pid, "init.c no longer sets idVendor/idProduct with usbwr");
  assert.equal(EMOS_CONSOLE_USB.usbVendorId, parseInt(vid[1], 16));
  assert.equal(EMOS_CONSOLE_USB.usbProductId, parseInt(pid[1], 16));
});

t("filtered by default, every port once asked", () => {
  assert.deepEqual(serialPickerOptions(false), { filters: [{ usbVendorId: 0x1949, usbProductId: 0x2007 }] });
  assert.deepEqual(serialPickerOptions(true), {});
});

t("a claim failure names the adb server and the command", () => {
  // webadb 2.1.0's DeviceBusyError, with Chrome's NetworkError as its cause.
  const busy = new Error("The device is already in used by another program",
    { cause: Object.assign(new Error("Unable to claim interface."), { name: "NetworkError" }) });
  const hint = usbClaimHint(busy);
  assert.match(hint, /adb server/);
  assert.match(hint, /`adb kill-server`/);
  // Chrome's own error, if it ever arrives unwrapped.
  const raw = Object.assign(new Error("Failed to execute 'claimInterface' on 'USBDevice': Unable to claim interface."),
    { name: "NetworkError" });
  assert.equal(usbClaimHint(raw), hint);
});

t("other failures keep their own message", () => {
  assert.equal(usbClaimHint(Object.assign(new Error("Access denied."), { name: "SecurityError" })), null);
  assert.equal(usbClaimHint(new Error("No device selected.")), null);
  assert.equal(usbClaimHint(undefined), null);
});

console.log(`wizard_pickers: ${n} checks passed`);
