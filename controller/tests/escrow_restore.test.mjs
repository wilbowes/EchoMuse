// Tests for the restore guard in dashboard.jsx (#1345): escrowFileName,
// bootHeaderShape, sameBootShape and decideRestore.
//
//     node controller/tests/escrow_restore.test.mjs
//
// Source extraction rather than import, as boot_target.test.mjs explains.
// "Restore escrowed boot image" writes a boot partition from a file the
// operator picks. Before this guard any file starting "ANDROID!" was written,
// whichever Echo (or board) it came from. The header values below are real:
// a donut's (Echo Dot 3, arm64) and a radar's (Echo 2, 32-bit kernel) stock
// boot images, read 2026-11; the rest of each header is synthetic.

import { readFileSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";
import assert from "assert/strict";

const HERE = dirname(fileURLToPath(import.meta.url));
const src = readFileSync(join(HERE, "..", "static", "dashboard.jsx"), "utf8");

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
const re = src.match(/^const _SERIAL_RE = .*;$/m);
if (!re) throw new Error("dashboard.jsx no longer defines _SERIAL_RE");
const names = ["escrowFileName", "bootHeaderShape", "sameBootShape", "decideRestore"];
const mod = await import("data:text/javascript;base64," + Buffer.from(
  re[0] + "\n" + names.map(liftFunction).join("\n") + `\nexport { ${names.join(", ")} };`
).toString("base64"));
const { escrowFileName, bootHeaderShape, sameBootShape, decideRestore } = mod;

let n = 0;
const t = (name, fn) => { fn(); n++; };

function header({ kaddr, tags, page = 2048, cmdline }) {
  const b = new Uint8Array(4096);
  b.set(new TextEncoder().encode("ANDROID!"), 0);
  const v = new DataView(b.buffer);
  v.setUint32(12, kaddr, true);
  v.setUint32(20, 0x44000000, true); // ramdisk address: an emOS build may move it
  v.setUint32(32, tags, true);
  v.setUint32(36, page, true);
  b.set(new TextEncoder().encode(cmdline), 64);
  return b;
}
const DONUT = header({ kaddr: 0x40080000, tags: 0x4e000000,
  cmdline: "bootopt=64S3,32N2,64N2 lowmemorykiller.minfree=1536,2048" });
const DONUT_EMOS = header({ kaddr: 0x40080000, tags: 0x4e000000,
  cmdline: "bootopt=64S3,32N2,64N2 initrd=0x44000000,123456 emos.system=1" });
const RADAR = header({ kaddr: 0x40008000, tags: 0x48000000,
  cmdline: "bootopt=64S3,32N2,32N2 lowmemorykiller.minfree=1536,2048" });

const A = "G09099990000AB12", B = "G09099990000CD34";

t("file name carries the serial's last four, and stays as before without one", () => {
  const md5 = "0123456789abcdef0123456789abcdef";
  assert.equal(escrowFileName("echomuse-stock-boot", A, md5), "echomuse-stock-boot-AB12-01234567.img");
  assert.equal(escrowFileName("echomuse-boot-before-patch", "g090abcab12", md5),
               "echomuse-boot-before-patch-AB12-01234567.img");
  assert.equal(escrowFileName("echomuse-stock-boot", null, md5), "echomuse-stock-boot-01234567.img");
  assert.equal(escrowFileName("echomuse-stock-boot", "unknown serial!", md5), "echomuse-stock-boot-01234567.img");
});

t("header shape: board fields read, emOS rebuild of the same board matches, another board does not", () => {
  const d = bootHeaderShape(DONUT);
  assert.deepEqual(d, { kernelAddr: 0x40080000, tagsAddr: 0x4e000000, pageSize: 2048, bootopt: "64S3,32N2,64N2" });
  assert.ok(sameBootShape(d, bootHeaderShape(DONUT_EMOS)));
  assert.ok(!sameBootShape(d, bootHeaderShape(RADAR)));
  assert.equal(bootHeaderShape(new Uint8Array(4096)), null);
  assert.equal(bootHeaderShape(DONUT.slice(0, 100)), null);
  assert.ok(!sameBootShape(d, null));
});

t("in-page escrow: written for the same Echo, refused for a re-plugged other one", () => {
  assert.equal(decideRestore({ source: "session", deviceSerial: A, sessionSerial: A }).write, true);
  const r = decideRestore({ source: "session", deviceSerial: B, sessionSerial: A });
  assert.equal(r.write, false);
  assert.match(r.refuse, /came from Echo AB12.*connected now is CD34/s);
  // A serial that could not be read on either side does not block the
  // session's own bytes: that was the only behaviour before.
  assert.equal(decideRestore({ source: "session", deviceSerial: null, sessionSerial: A }).write, true);
});

t("file with a matching record is written without asking (identical twins included)", () => {
  const r = decideRestore({ source: "file", deviceSerial: B, check: { verdict: "match", owner: "CD34" } });
  assert.deepEqual(r, { write: true, confirm: null, refuse: null });
});

t("file recorded only for another Echo is refused, no override, dd named", () => {
  const r = decideRestore({ source: "file", deviceSerial: A, target: "/dev/block/mmcblk0p17",
    check: { verdict: "foreign", owner: "CD34" }, fileShape: bootHeaderShape(DONUT), partShape: bootHeaderShape(DONUT) });
  assert.equal(r.write, false);
  assert.equal(r.confirm, null);
  assert.match(r.refuse, /not escrowed from Echo AB12; this controller escrowed it from Echo CD34/);
  assert.match(r.refuse, /dd if=<the \.img> of=\/dev\/block\/mmcblk0p17/);
});

t("no record: another board's image is refused outright", () => {
  const r = decideRestore({ source: "file", deviceSerial: A, check: { verdict: "no_record", owner: null },
    fileShape: bootHeaderShape(RADAR), partShape: bootHeaderShape(DONUT_EMOS) });
  assert.equal(r.write, false);
  assert.equal(r.confirm, null);
  assert.match(r.refuse, /different board/);
});

t("no record, same board: asked, never written silently", () => {
  const r = decideRestore({ source: "file", deviceSerial: A, check: { verdict: "no_record", owner: "CD34" },
    fileShape: bootHeaderShape(DONUT), partShape: bootHeaderShape(DONUT_EMOS) });
  assert.equal(r.write, false);
  assert.equal(r.refuse, null);
  assert.match(r.confirm, /no record .* Echo AB12\. It escrowed the same bytes from Echo CD34/);
  assert.match(r.confirm, /header matches/);
});

t("no answer from the controller, or an unreadable partition: asked, and says what was not checked", () => {
  const r = decideRestore({ source: "file", deviceSerial: null, check: null,
    fileShape: bootHeaderShape(DONUT), partShape: null });
  assert.equal(r.write, false);
  assert.match(r.confirm, /\(serial unreadable\)/);
  assert.match(r.confirm, /could not be read to compare/);
});

console.log(`escrow_restore: ${n} checks passed`);
