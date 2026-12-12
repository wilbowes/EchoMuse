// Tests for fleetOverrides(), overrideText() and skippedBySave() in
// dashboard.jsx — the fleet page saying which Echoes a fleet change does not
// reach, because they keep their own settings for that section.
//
//     node controller/tests/fleet_overrides.test.mjs
//
// Source extraction rather than import, for the reason the other dashboard
// tests give: the dashboard compiles to one classic script.
//
// Known issue through 2.28.0-ea.4: "A fleet setting saved while an Echo has
// its own value for it changes nothing on that Echo, and the fleet page does
// not say so."

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");

function liftFunction(name) {
  const start = src.indexOf(`function ${name}`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}()`);
  let depth = 0, i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(start, i + 1);
}
function liftConst(name) {
  const start = src.indexOf(`const ${name} = {`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}`);
  let depth = 0, i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(src.indexOf("{", start), i + 1);
}

const CONFIG_SECTIONS = eval(`(${liftConst("CONFIG_SECTIONS")})`);
const KEY_SECTION = {};
Object.entries(CONFIG_SECTIONS).forEach(([sid, keys]) => keys.forEach(k => { KEY_SECTION[k] = sid; }));
const fleetOverrides = eval(`(${liftFunction("fleetOverrides")})`);
const echoesPhrase = eval(`(${liftFunction("echoesPhrase")})`);
const overrideText = eval(`(${liftFunction("overrideText")})`);
const skippedBySave = eval(`(${liftFunction("skippedBySave")})`);

let fails = 0;
function check(what, cond) {
  if (!cond) { console.error(`FAIL ${what}`); fails++; }
  else console.log(`ok   ${what}`);
}
const eq = (a, b) => JSON.stringify(a) === JSON.stringify(b);

const devices = [
  { device_id: "A1", label: "Office", approved: true, config_sections: ["wakeword"] },
  { device_id: "B2", label: "Kitchen", approved: true, config_sections: ["wakeword", "ring"] },
  { device_id: "C3", label: "Lounge", approved: true, config_sections: [] },
  { device_id: "D4", label: "New one", approved: false, config_sections: ["ring"] },
  { device_id: "E5", label: "", approved: true, config_sections: ["playback", "nosuch"] },
];
const o = fleetOverrides(devices);

check("each overridden section lists its Echoes, sorted",
  eq(o.wakeword, ["Kitchen", "Office"]) && eq(o.ring, ["Kitchen"]));
check("a pending Echo is not counted", !(o.ring || []).includes("New one"));
check("an Echo following the fleet is not listed", !Object.values(o).flat().includes("Lounge"));
check("an unlabelled Echo is named by its id", eq(o.playback, ["E5"]));
check("an unknown section id is ignored", !("nosuch" in o));
check("no devices, no overrides", eq(fleetOverrides([]), {}) && eq(fleetOverrides(null), {}));

check("one name", overrideText(["Office"]) === "Office has its own settings");
check("two names", overrideText(["Kitchen", "Office"]) === "Kitchen and Office have their own settings");
check("three or more are counted", overrideText(["a", "b", "c"]) === "3 Echoes have their own settings");
check("none is empty", overrideText([]) === "" && overrideText(undefined) === "");
check("a big fleet is counted, never listed",
  overrideText(Array.from({ length: 40 }, (_, i) => `Echo ${i}`)) === "40 Echoes have their own settings");

// The save message uses the same phrase, so it stays one line however many
// Echoes keep their own settings.
check("phrase: one, two, many",
  echoesPhrase(["a"]) === "a" && echoesPhrase(["a", "b"]) === "a and b"
  && echoesPhrase(["a", "b", "c", "d"]) === "4 Echoes");
check("the save message names skipped Echoes through echoesPhrase",
  src.includes("Not changed on ${echoesPhrase(skipped)}"));
check("the hover list is capped",
  src.includes("overrides[id].slice(0, 8)"));

const before = { owwThreshold: 0.5, ledListenColor: "#00b400", eqBands: [0, 0] };
check("a wake word change skips the Echoes overriding wake word",
  eq(skippedBySave(before, { ...before, owwThreshold: 0.45 }, o), ["Kitchen", "Office"]));
check("a ring change skips only the ring override",
  eq(skippedBySave(before, { ...before, ledListenColor: "#ff0000" }, o), ["Kitchen"]));
check("an array value compared by content",
  eq(skippedBySave(before, { ...before, eqBands: [0, 0] }, o), []));
check("a change in a section nobody overrides skips no one",
  eq(skippedBySave({ agcEnabled: true }, { agcEnabled: false }, o), []));
check("no change skips no one", eq(skippedBySave(before, { ...before }, o), []));
check("a key with no section is ignored",
  eq(skippedBySave({ startupVolume: 80 }, { startupVolume: 50 }, o), []));

process.exit(fails ? 1 : 0);
