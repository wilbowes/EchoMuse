// Tests for assignWakeSlot() in dashboard.jsx — the rule behind the wake word
// tiles' "1" and "2" badges (#112).
//
//     node controller/tests/wake_slots.test.mjs
//
// Source extraction rather than import, for the reason boot_target.test.mjs
// gives: the dashboard compiles to one classic script with no module boundary.
//
// Under test: the two slots can never hold the same model or two models that
// say the same phrase (the controller refuses that pair too,
// em_device_config.validate_wake_words), word 1 is never left empty, and a
// swap carries each word's sensitivity with it.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");

function liftFunction(name) {
  const start = src.indexOf(`function ${name}(`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}()`);
  let depth = 0, i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(start, i + 1);
}

const assignWakeSlot = new Function(
  `${liftFunction("wwModelLabel")}\n${liftFunction("wakePhrase")}\n` +
  `${liftFunction("assignWakeSlot")}\nreturn assignWakeSlot;`)();

let fails = 0;
function check(what, cond) {
  if (cond) { console.log(`ok    ${what}`); }
  else { console.log(`FAIL  ${what}`); fails++; }
}
const eq = (a, b) => JSON.stringify(a) === JSON.stringify(b);

const V = "/app/data/oww_models/Hey_Verona.onnx";
const V7 = "/app/data/oww_models/Hey_Verona_v7.onnx";
const M = "hey_mycroft_v0.1", J = "hey_jarvis_v0.1";
const one = { owwModel: V, owwModel2: "", owwThreshold: 0.5, owwThreshold2: 0.5 };
const two = { owwModel: V, owwModel2: M, owwThreshold: 0.4, owwThreshold2: 0.7 };

// ── slot 1 ──────────────────────────────────────────────────────────────────
check("slot 1: another word replaces word 1", eq(assignWakeSlot(one, J, 1), { owwModel: J }));
check("slot 1: word 1 again changes nothing", eq(assignWakeSlot(two, V, 1), {}));
check("slot 1: word 2 swaps, sensitivities with them",
      eq(assignWakeSlot(two, M, 1),
         { owwModel: M, owwModel2: V, owwThreshold: 0.7, owwThreshold2: 0.4 }));
check("slot 1: a word saying word 2's phrase is refused",
      assignWakeSlot({ ...two, owwModel: J, owwModel2: V }, V7, 1) === null);

// ── slot 2 ──────────────────────────────────────────────────────────────────
check("slot 2: another word becomes word 2", eq(assignWakeSlot(one, M, 2), { owwModel2: M }));
check("slot 2: word 2 again clears it", eq(assignWakeSlot(two, M, 2), { owwModel2: "" }));
check("slot 2: word 1 swaps when there is a word 2",
      eq(assignWakeSlot(two, V, 2),
         { owwModel: M, owwModel2: V, owwThreshold: 0.7, owwThreshold2: 0.4 }));
check("slot 2: word 1 with no word 2 is refused (word 1 never empty)",
      assignWakeSlot(one, V, 2) === null);
check("slot 2: another version of word 1's phrase is refused",
      assignWakeSlot(one, V7, 2) === null);
check("slot 2: a stock word against its own name is refused",
      assignWakeSlot({ owwModel: M, owwModel2: "" }, "hey_mycroft_v0.2", 2) === null);

// ── no result ever puts one model in both slots ─────────────────────────────
for (const cfg of [one, two, { owwModel: M, owwModel2: J }]) {
  for (const v of [V, V7, M, J, "alexa_v0.1"]) {
    for (const slot of [1, 2]) {
      const p = assignWakeSlot(cfg, v, slot);
      if (!p) continue;
      const after = { ...cfg, ...p };
      if (after.owwModel2 && after.owwModel === after.owwModel2) {
        check(`never both slots: ${JSON.stringify(cfg)} ${v} -> ${slot}`, false);
      }
      if (!after.owwModel) check(`word 1 never empty: ${v} -> ${slot}`, false);
    }
  }
}
check("no assignment puts one model in both slots or empties word 1", true);

if (fails) { console.log(`\n${fails} failed`); process.exit(1); }
console.log("\nall passed");
