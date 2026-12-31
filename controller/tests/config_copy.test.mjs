// Config-tab wording in dashboard.jsx that has to agree with what an Echo does.
//
//     node controller/tests/config_copy.test.mjs
//
// Each check reads the behaviour from its own source (the firmware's AEC tail
// and microphone arrays) rather than repeating a number here.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";

const HERE = dirname(fileURLToPath(import.meta.url));
const read = (...p) => readFileSync(join(HERE, "..", "..", ...p), "utf8");
const src = read("controller", "static", "dashboard.jsx");
const aec = read("device", "internal", "aec", "aec.go");
const hw = read("device", "pkg", "board", "hardware.go");
const lift = (name) => {
  const start = src.indexOf(`function ${name}(`);
  if (start < 0) throw new Error(`dashboard.jsx no longer defines ${name}()`);
  return src.slice(start, src.indexOf("\n}\n", start) + 2);
};
const { _micLayout, _micNearest, _wakeMicChoices } = new Function(
  `${lift("_micLayout")}\n${lift("_micNearest")}\n${lift("_wakeMicChoices")}\nreturn { _micLayout, _micNearest, _wakeMicChoices };`)();

let fails = 0;
function check(what, cond) {
  if (cond) console.log(`ok    ${what}`);
  else { console.log(`FAIL  ${what}`); fails++; }
}

const tail = Number((aec.match(/^\s*hwTailMs = (\d+)/m) || [])[1]);
check(`the hardware AEC tail shown is the firmware's (${tail}ms)`,
      tail > 0 && src.includes(`'fixed at ${tail}ms — this device has a hardware echo reference'`));

// Edge mics per board, counted from the firmware's own arrays.
const angles = (name) => {
  const a = hw.slice(hw.indexOf(`var ${name} = MicArray{`));
  const p = a.slice(a.indexOf("Perimeter: []Mic{") + 17, a.indexOf("Centre:"));
  return [...p.matchAll(/\{(?:Ch: )?\d+, (?:Angle: )?(\d+)\}/g)].map(m => Number(m[1]));
};
for (const [board, array] of [["biscuit", "biscuitMics"], ["donut", "donutMics"]]) {
  const n = angles(array).length;
  check(`${board}: the picture draws the firmware's mics, in its order`,
        n > 0 && _micLayout(board).angles.join() === angles(array).join());
  const block = hw.slice(hw.indexOf(`var ${array} = MicArray{`));
  check(`${board}: a centre mic only where there is one`,
        _micLayout(board).centre === (Number(block.match(/Centre:\s*(-?\d+)/)[1]) >= 0));
  // The same pairs beamformer_test.go's TestFrontAndRearMicrophones holds the
  // firmware to.
  const [front, rear] = { biscuit: ["mk4", "mk1"], donut: ["mk2", "mk4"] }[board];
  check(`${board}: Front lights ${front} at the bottom, Rear ${rear} at the top`,
        _micNearest(board, 180) === front && _micNearest(board, 0) === rear);
  const c = _wakeMicChoices(board);
  const top = Math.max(...c.options.map(o => o.value));
  check(`${board}: offers no mic past its ${n}`, n > 0 && top === n);
  check(`${board}: every stored value shows as one of the choices`,
        [0, 1, 2, 3, 4, 5, 6].every(v => c.options.some(o => o.value === c.shown(v))));
}
// "Sends nothing until it hears it" is untrue of an Echo with wake clips on
// (docs/listening.md, "What is honest to claim").
const { privateListeningText, listenStatusText } = new Function(
  `${lift("privateListeningText")}\n${lift("listenStatusText")}\nreturn { privateListeningText, listenStatusText };`)();
for (const [where, text] of [["the setting", privateListeningText], ["the Now line", listenStatusText]]) {
  check(`${where}: names the 2 seconds before a wake when the Echo sends them`,
        /2 seconds before/.test(text({ state: "local", clips: true })));
  check(`${where}: does not name them when it doesn't`,
        !/2 seconds/.test(text({ state: "local", clips: false })));
}
check("the fleet page, with no Echo to ask, names the exception",
      /Save wake clips on also sends the 2 seconds before/.test(privateListeningText(undefined)));
check("the setting shows that text", src.includes("? privateListeningText(listen)"));

check("the Dot 3rd gen is not offered a centre mic",
      !_wakeMicChoices("donut").options.some(o => o.label === "Centre"));
check("radar, the fleet view and an unknown board get the full array",
      ["radar", "", "unknown"].every(b => _wakeMicChoices(b).options.length === 7));

check("Speex denoise is disabled where it does nothing",
      /label="Speex denoise"[\s\S]{0,260}disabled=\{onDeviceMode\(config\) === 'on'\}/.test(src));
check("the Advanced section does not say wake-word turns stream continuously",
      !/Wake-word turns stream continuously/.test(src));

// A key missing from the config shows the shipped default, not a number of the
// page's own: AEC and barge-in read as off, and AEC delay as 250ms. Python
// literals, so only the plain scalars are compared.
const db = read("controller", "em_db.py");
const defaults = db.slice(db.indexOf("DEFAULT_DEVICE_CONFIG"));
const form = lift("DeviceConfigForm");
let compared = 0;
for (const [, key, shown] of form.matchAll(/config\.(\w+) \?\? (true|false|-?[\d.]+)\b/g)) {
  const d = (defaults.match(new RegExp(`^    "${key}":\\s*(True|False|-?[\\d.]+)`, "m")) || [])[1];
  if (d === undefined) continue;
  compared++;
  const same = /^[TF]/.test(d) ? d.toLowerCase() === shown : Number(d) === Number(shown);
  check(`${key} unset shows ${shown}, the default is ${d}`, same);
}
check(`fallbacks compared (${compared})`, compared >= 10);

// Which side runs the wake word is a setting, so the badge follows it.
check("02 Wake word's badge follows the detection mode",
      /title="Wake word"\s+chips=\{<>\s+\{onDeviceMode\(config\) !== 'off' && <ScopeChip tone="device">/.test(form));
check("the Android Bluetooth warning is dropped only for a known emOS Echo",
      form.includes("androidBluetooth = true") && src.includes("androidBluetooth={device.baseOs !== 'emos'}"));

// The update notice: the published compose file by name, and none under ingress.
check("the Docker update command names the published compose file",
      /CTRL_UPDATE_COMMAND = 'docker compose -f docker-compose\.deploy\.yml pull/.test(src)
      && src.includes("{!isIngress() && <pre"));
check("no message promises mDNS discovery", !/within ~30s via mDNS|discover the controller via mDNS/.test(src));

console.log(fails ? "\nFAILED" : "\nall ok");
process.exit(fails ? 1 : 0);
