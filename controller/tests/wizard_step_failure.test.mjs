// Tests for the pure pieces behind the wizard's failure and recovery text.
//
//     node controller/tests/wizard_step_failure.test.mjs
//
// Lifted out of dashboard.jsx as wizard_log_class.test.mjs does.
//
// _f1r30sVerdict decides whether step 3 asks for f1r30s.zip. Reading a probe
// that never ran as "absent" would send someone with a dropped USB link to a
// file picker. _stepFailureReason is what the panel shows as the reason; on
// 2026-10-11 the panel said only "Click Retry first" for a missing file that
// no retry could supply.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");

function liftFunction(name) {
  const start = src.indexOf(`function ${name}`);
  if (start < 0) {
    throw new Error(`dashboard.jsx no longer defines ${name}() — if it was `
                  + `renamed or moved, update this test to match`);
  }
  let depth = 0;
  let i = src.indexOf("{", start);
  for (; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") { depth--; if (depth === 0) break; }
  }
  return src.slice(start, i + 1);
}

const code = [
  liftFunction("_f1r30sVerdict"),
  liftFunction("_stepFailureReason"),
  liftFunction("_wrongMode"),
  liftFunction("_twrpRoute"),
  "export { _f1r30sVerdict, _stepFailureReason, _wrongMode, _twrpRoute };",
].join("\n");

const { _f1r30sVerdict, _stepFailureReason, _wrongMode, _twrpRoute } = await import(
  "data:text/javascript;base64," + Buffer.from(code).toString("base64"));

let failures = 0;
function check(label, got, want) {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) {
    failures++;
    console.error(`FAIL  ${label}\n      got  ${g}\n      want ${w}`);
  } else {
    console.log(`ok    ${label}`);
  }
}

check("present", _f1r30sVerdict("F1R30S=yes\n_F1CHK\n"), { ran: true, present: true });
check("present, CRLF from adb", _f1r30sVerdict("F1R30S=yes\r\n_F1CHK\r\n").ran, true);
check("absent", _f1r30sVerdict("_F1CHK\n"), { ran: true, present: false });
check("probe never ran: empty", _f1r30sVerdict(""), { ran: false, present: false });
check("probe never ran: undefined", _f1r30sVerdict(undefined), { ran: false, present: false });
check("probe cut short is not present", _f1r30sVerdict("F1R30S=yes\n"), { ran: false, present: false });
check("a path that only mentions it", _f1r30sVerdict("xF1R30S=yesx\n_F1CHK"), { ran: true, present: false });

check("first paragraph only",
  _stepFailureReason("f1r30s.zip is not on this Echo.\n\nunzip said:\ncan't open"),
  "f1r30s.zip is not on this Echo.");
check("single paragraph kept whole", _stepFailureReason("  It failed. "), "It failed.");
check("blank line with spaces still splits", _stepFailureReason("A\n  \nB"), "A");
check("nothing in, nothing out", _stepFailureReason(undefined), "");

// A serial step printed "this step needs undefined" to someone in the middle
// of a restore.
check("a serial step accepts TWRP", _wrongMode("serial", "twrp"), false);
check("a TWRP step refuses Android", _wrongMode("twrp", "android"), true);
check("a TWRP step accepts TWRP", _wrongMode("twrp", "twrp"), false);
check("an unknown banner is not a mismatch", _wrongMode("twrp", "unknown"), false);

for (const board of ["radar", "donut"])
  check(`${board} is never told to hold a button`, /hold|unplug/.test(_twrpRoute(board)), false);
check("a Dot 2nd gen gets the button", /hold \+/.test(_twrpRoute("biscuit")), true);
check("an unread board names the model the button is for",
  /Echo Dot 2nd gen/.test(_twrpRoute("")), true);

// The ring guide. emOS before 2027.1.0 turned the two bottom segments red after
// two minutes without WiFi, so red alone is not a failure. Later ones stay blue.
const guide = src.slice(src.indexOf("Blue arc growing"), src.indexOf("Restore escrowed boot image</strong>. About"));
check("the ring guide was found", guide.length > 500 && guide.length < 6000, true);
check("red at the bottom is called normal", /before 2027\.1\.0 they turn red after two minutes\. That is normal/.test(guide), true);
check("red alone never means failure", /red, stopped/i.test(guide), false);
check("no advice needs a TWRP screen", /Wipe → Format Data|Reboot → System/.test(src), false);

if (failures) { console.error(`\n${failures} failed`); process.exit(1); }
console.log("\nall passed");
