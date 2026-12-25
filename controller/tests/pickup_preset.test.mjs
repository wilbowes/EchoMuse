// Tests for _pickupPreset() in dashboard.jsx: which Pickup picture a config
// highlights.
//
//     node controller/tests/pickup_preset.test.mjs
//
// The default (beamforming on, no fixed angle) is automatic mic choice, and it
// highlighted Omni. Clicking Omni then turned beamforming off with nothing
// changing on screen, and only two Advanced controls brought it back.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");
const db = readFileSync(join(HERE, "..", "em_db.py"), "utf8");
const start = src.indexOf("function _pickupPreset(");
if (start < 0) throw new Error("dashboard.jsx no longer defines _pickupPreset()");
const _pickupPreset = eval(`(${src.slice(start, src.indexOf("\n}\n", start) + 2)})`);

let fails = 0;
function check(what, cond) {
  if (cond) console.log(`ok    ${what}`);
  else { console.log(`FAIL  ${what}`); fails++; }
}
const is = (cfg, want) => check(`${JSON.stringify(cfg)} -> ${want}`, _pickupPreset(cfg) === want);

// The controller's own defaults, read from em_db.py, are Auto.
const dflt = {
  beamformingEnabled: /"beamformingEnabled": True/.test(db),
  beamAngle: Number((db.match(/"beamAngle":\s*(-?\d+)/) || [])[1]),
};
is(dflt, "auto");
is({}, "auto");
is({ beamformingEnabled: false, beamAngle: -1 }, "omni");
is({ beamformingEnabled: true, beamAngle: 180 }, "front");
is({ beamformingEnabled: true, beamAngle: 0 }, "rear");
// Off means off, whatever angle is left behind: Beamformer.Lock does nothing.
is({ beamformingEnabled: false, beamAngle: 90 }, "omni");
// An angle set by hand is none of the pictures. 90 and 270 are what Front and
// Rear used to send: the mics at 3 and 9 o'clock, which are neither.
for (const a of [45, 90, 270]) is({ beamformingEnabled: true, beamAngle: a }, null);

// Every preset, once clicked, is the one highlighted: no two write the same.
const block = src.slice(src.indexOf("const PRESETS = {"), src.indexOf("};", src.indexOf("const PRESETS = {")));
const rows = [...block.matchAll(/^\s+(\w+):\s+\{ beamAngle: (-?\d+),\s+beamformingEnabled: (true|false)/gm)];
check("four presets, Auto first", rows.map(r => r[1]).join() === "auto,omni,front,rear");
for (const [, key, angle, on] of rows) {
  is({ beamAngle: Number(angle), beamformingEnabled: on === "true" }, key);
}

console.log(fails ? "\nFAILED" : "\nall ok");
process.exit(fails ? 1 : 0);
