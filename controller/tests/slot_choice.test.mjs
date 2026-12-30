// Tests for classifyBootSlots() and chooseBootSlots() in dashboard.jsx — the
// rule that decides which boot slot keeps stock FireOS and which one emOS is
// written to.
//
//     node controller/tests/slot_choice.test.mjs
//
// Source extraction rather than import, for the reason boot_target.test.mjs
// gives: the dashboard compiles to one classic script with no module boundary.
//
// What is under test is the preservation of the only stock FireOS boot image
// on the device. It is the build reference for every future emOS image, and
// the only way back to FireOS — we ship neither a kernel nor a userspace, so
// once both slots hold emOS there is nothing on the device to rebuild from.
// The previous rule wrote whichever slot the device had BOOTED, which on a
// stock device is the slot the stock image is in, so it destroyed it every
// time.

import { readFileSync } from "fs";
import { createHash } from "crypto";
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

const classifyBootSlots = eval(`(${liftFunction("classifyBootSlots")})`);
const chooseBootSlots = eval(`(${liftFunction("chooseBootSlots")})`);
const bootImageIntact = eval(`(async ${liftFunction("bootImageIntact")})`);

let fails = 0;
function check(what, cond) {
  if (cond) { console.log(`ok    ${what}`); }
  else { console.log(`FAIL  ${what}`); fails++; }
}

const SYS = "SYS a /dev/block/mmcblk0p13\nSYS b /dev/block/mmcblk0p14";
const probe = (a, b) =>
  `SLOT a ${a} /dev/block/mmcblk0p10\nSLOT b ${b} /dev/block/mmcblk0p11\n${SYS}`;

// ── the parser ──────────────────────────────────────────────────────────────
{
  const s = classifyBootSlots(probe("stock", "empty"));
  check("parses both slot states", s.a.state === "stock" && s.b.state === "empty");
  check("parses slot devices", s.a.dev === "/dev/block/mmcblk0p10");
  check("parses the system map", s.sys.a === "/dev/block/mmcblk0p13");
}
{
  const s = classifyBootSlots("");
  check("nothing parsed reads as absent, never as usable",
        s.a.state === "absent" && s.b.state === "absent");
}

// ── where emOS goes: always slot A (#544) ────────────────────────────────────
//
// amonet v2's bootloader on biscuit starts boot_a whatever the BCB says; the
// BCB only changes androidboot.slot_suffix. Measured on the spare 2026-09-17
// (BCB B-active booted the image in boot_a with slot_suffix=_b) and in the
// #544 report (an image written to boot_b never ran). So the target is A in
// every case, and stock is kept in B.
const ALL = ["stock", "ours", "empty", "weird"];
{
  for (const a of ALL) for (const b of ALL) for (const suf of ["_a", "_b", ""]) {
    const r = chooseBootSlots(classifyBootSlots(probe(a, b)), suf);
    if (r.ok && r.target !== "a") {
      console.log(`FAIL  ${a}/${b}${suf}: target ${r.target}`); fails++;
    }
  }
  check("the target is slot A in every case, whatever the suffix says", true);
}
{
  // The #544 case: stock in both, booted A. Old rule wrote B, which never runs.
  const r = chooseBootSlots(classifyBootSlots(probe("stock", "stock")), "_a");
  check("stock/stock -> target A, built from A", r.ok && r.target === "a" && r.donor === "a");
  check("stock/stock -> B already stock, nothing to copy", r.ok && r.preserveDev === "");
  check("stock/stock -> system_a stamped", r.systemPart === 13);
  const r2 = chooseBootSlots(classifyBootSlots(probe("stock", "stock")), "_b");
  check("stock/stock with suffix _b decides the same way", r2.ok && r2.target === "a" && r2.donor === "a");
}
{
  // A holds the only stock image: copy it to B before overwriting A.
  for (const b of ["empty", "ours", "weird"]) {
    const r = chooseBootSlots(classifyBootSlots(probe("stock", b)), "_a");
    check(`stock/${b} -> copy A to B, then write A`,
          r.ok && r.target === "a" && r.donor === "a"
          && r.preserveDev === "/dev/block/mmcblk0p11");
  }
}
{
  // Stock only in B: the re-provision case. Build from B, leave B alone.
  for (const a of ["ours", "empty"]) {
    const r = chooseBootSlots(classifyBootSlots(probe(a, "stock")), "_a");
    check(`${a}/stock -> build from B, write A, copy nothing`,
          r.ok && r.donor === "b" && r.target === "a" && r.preserveDev === "");
    check(`${a}/stock -> system_b stamped`, r.systemPart === 14);
  }
}
{
  // The refusals.
  const r = chooseBootSlots(classifyBootSlots(probe("ours", "ours")), "_a");
  check("ours/ours refuses", !r.ok);
  check("ours/ours says how to recover", /escrowed boot image/.test(r.reason));
  check("empty/empty refuses", !chooseBootSlots(classifyBootSlots(probe("empty", "empty")), "_a").ok);
  check("no stock anywhere refuses", !chooseBootSlots(classifyBootSlots(probe("weird", "weird")), "_a").ok);
}

// ── things that must not become a write ─────────────────────────────────────
{
  // An unresolved system partition means an unstamped image, which silently
  // falls back to p13 — the WRONG userspace whenever the donor is B.
  const p = `SLOT a stock /dev/block/mmcblk0p10\nSLOT b empty /dev/block/mmcblk0p11`;
  check("no system map -> refuses rather than guessing", !chooseBootSlots(classifyBootSlots(p), "_a").ok);
}
{
  // A holds the only stock image and there is nowhere to keep a copy.
  const p = `SLOT a stock /dev/block/mmcblk0p10\nSLOT b absent\n${SYS}`;
  check("stock A with no slot B -> refuses", !chooseBootSlots(classifyBootSlots(p), "_a").ok);
  const p2 = `SLOT a stock /dev/block/mmcblk0p10\nSLOT b empty\n${SYS}`;
  check("stock A with an unresolved slot B -> refuses", !chooseBootSlots(classifyBootSlots(p2), "_a").ok);
}
{
  // Slot A unresolved: there is nowhere emOS can run from.
  const p = `SLOT a empty\nSLOT b stock /dev/block/mmcblk0p11\n${SYS}`;
  check("unresolved slot A -> refuses", !chooseBootSlots(classifyBootSlots(p), "_a").ok);
}
{
  // The stock copy is never the partition emOS is written to, and a stock
  // image in B is never overwritten.
  for (const a of ALL) for (const b of ALL) {
    const r = chooseBootSlots(classifyBootSlots(probe(a, b)), "_a");
    if (!r.ok) continue;
    if (r.preserveDev && r.preserveDev === r.targetDev) { console.log(`FAIL  copy===target ${a}/${b}`); fails++; }
    if (b === "stock" && r.preserveDev) { console.log(`FAIL  stock B overwritten ${a}/${b}`); fails++; }
    if (r.donor === "b" && r.donorDev !== "/dev/block/mmcblk0p11") { console.log(`FAIL  donorDev ${a}/${b}`); fails++; }
  }
  check("the copy never lands on the target, and a stock B is never overwritten", true);
}

// ── a slot with a good header and a cut-short body ───────────────────────────
//
// A write puts the header down first, so a copy to slot B that lost power, or
// failed its read-back twice, still says ANDROID! with a stock cmdline. It read
// as the kept stock image, and the next run overwrote slot A.
//
// The image is built here from the AOSP mkbootimg layout, not from
// bootImageIntact's own arithmetic: SHA-1(kernel, len, ramdisk, len, second,
// len), 20 bytes at offset 576 in a 32-byte field.
function stockImage({ page = 2048, kernel = 300001, ramdisk = 120007, second = 0,
                      cmdline = "bootopt=64S3,32N2,64N2", tail = 256 } = {}) {
  const u32 = n => { const b = Buffer.alloc(4); b.writeUInt32LE(n); return b; };
  const fill = (n, k) => Buffer.from(Array.from({ length: n }, (_, i) => (i * k + (i >> 8)) & 255 | 1));
  const pad = b => Buffer.concat([b, Buffer.alloc((page - b.length % page) % page)]);
  const parts = [fill(kernel, 7), fill(ramdisk, 13), fill(second, 29)];
  const h = createHash("sha1");
  for (const p of parts) { h.update(p); h.update(u32(p.length)); }
  const hdr = Buffer.alloc(page);
  hdr.write("ANDROID!", 0);
  hdr.writeUInt32LE(kernel, 8); hdr.writeUInt32LE(ramdisk, 16); hdr.writeUInt32LE(second, 24);
  hdr.writeUInt32LE(page, 36);
  hdr.write(cmdline, 64);
  h.digest().copy(hdr, 576);
  const body = Buffer.concat([hdr, ...parts.map(pad), fill(tail, 3)]);
  return new Uint8Array(Buffer.concat([body, Buffer.alloc(1048576 - body.length)]));
}
{
  const good = stockImage();
  check("a complete stock image is intact", await bootImageIntact(good));
  check("...at a 4096-byte page, and with a second image",
        await bootImageIntact(stockImage({ page: 4096, second: 5000 })));
  check("...in a view that does not start at byte 0 of its buffer", await (() => {
    const w = new Uint8Array(good.length + 17); w.set(good, 17);
    return bootImageIntact(w.subarray(17));
  })());
  const patched = good.slice();
  patched.set(Buffer.from(" androidboot.selinux=permissive"), 64 + 23);
  check("our permissive cmdline does not break it: the id does not cover it",
        await bootImageIntact(patched));

  // Cut at the start, inside each part and one byte short, over zeros and over
  // what an earlier, different image left there.
  const other = stockImage({ kernel: 290000, ramdisk: 130000 });
  const end = 2048 + Math.ceil(300001 / 2048) * 2048 + 120007;
  let trusted = [];
  for (const cut of [2048, 4096, 150000, 303104, 400000, end - 1]) {
    for (const under of [new Uint8Array(good.length), other]) {
      const half = under.slice(); half.set(good.subarray(0, cut));
      if (await bootImageIntact(half)) trusted.push(cut);
    }
  }
  check(`a copy cut short anywhere is not intact ${trusted}`, trusted.length === 0);

  const noId = good.slice(); noId.fill(0, 576, 608);
  check("an empty id proves nothing", !(await bootImageIntact(noId)));
  const huge = good.slice(); new DataView(huge.buffer).setUint32(8, 0xfffffff0, true);
  check("a size past the end of the slot is not intact", !(await bootImageIntact(huge)));
  check("a truncated read is not intact", !(await bootImageIntact(good.subarray(0, 600))));
  check("nothing read is not intact", !(await bootImageIntact(null)));
}
{
  const r = chooseBootSlots(classifyBootSlots(probe("stock", "partial")), "_a");
  check("stock/partial -> copy A over B again before writing A",
        r.ok && r.donor === "a" && r.preserveDev === "/dev/block/mmcblk0p11"
        && /incomplete copy/.test(r.reason));
  const r2 = chooseBootSlots(classifyBootSlots(probe("partial", "stock")), "_a");
  check("partial/stock -> build from B, never from the cut-short A",
        r2.ok && r2.donor === "b" && r2.preserveDev === "");
  for (const [a, b, slot] of [["ours", "partial", "B"], ["partial", "empty", "A"],
                              ["partial", "partial", "A and slot B"]]) {
    const x = chooseBootSlots(classifyBootSlots(probe(a, b)), "_a");
    check(`${a}/${b} refuses and names slot ${slot}`,
          !x.ok && x.reason.includes(`slot ${slot} is incomplete`));
  }
}
{
  // The wiring: every slot is proven BEFORE the plan is made, and the bytes
  // escrowed are the bytes proven.
  const esc = liftFunction("runEscrowBoot");
  const proof = esc.indexOf("await bootImageIntact(bytes)");
  check("the slots are proven before the plan is chosen",
        proof > 0 && esc.indexOf("slots[x].state = 'partial'") > proof
        && esc.indexOf("chooseBootSlots(slots") > esc.indexOf("slots[x].state = 'partial'"));
  check("the escrow is the proven copy", esc.includes("held[plan.donor]"));
}
{
  // Cancelling a boot write only hides it: the write carries on.
  check("Cancel step is not offered while the boot partition is written",
        /\{running && !bootWrite && \([\s\S]{0,200}Cancel step/.test(src)
        && (src.match(/>Cancel step</g) || []).length === 1);
  const bw = src.slice(src.indexOf("const bootWrite ="), src.indexOf(";", src.indexOf("const bootWrite =")));
  check("...in the flash, the FireOS patch, Magisk and a restore",
        ["restoring", "'flash_emos'", "'patch_boot'", "'install_magisk'"].every(x => bw.includes(x)));
}

// ── the flash and escrow use the plan ────────────────────────────────────────
{
  const flash = liftFunction("runFlashEmos");
  const copyAt = flash.indexOf("emosPlan.preserveDev");
  const writeAt = flash.indexOf("emosImage.bytes, emosImage.md5, 'emOS image'");
  check("the stock copy happens before emOS is written", copyAt > 0 && writeAt > copyAt);
  check("a failed copy stops before slot A is touched",
        /throw new Error\(`\$\{perr\}/.test(flash.slice(copyAt, writeAt)));
  check("the escrow reads the donor slot", /const refDev = plan \? plan\.donorDev : boot\.target;/.test(src));
}

// ── the probe's own marker test ─────────────────────────────────────────────
//
// classifyBootSlots only parses what the probe decided, so the decision of
// ours-vs-stock is made in SHELL and no test above can reach it. This checks
// the case statement itself, not the comment above it — a grep that matched
// the prose would be satisfied by the explanation of the bug.
//
// Both markers are required. `emos.system=` is stamped only since the stamp
// existed; every emOS image built before it carries `ramoops.mem_address=`
// and nothing else. Matching on the stamp alone read a FIELDED emOS image as
// stock — measured on the spare 2026-09-14, slot B — which would have made
// the wizard escrow an emOS image as the stock recovery image.
{
  const line = src.split("\n").find(l => l.includes("*emos.system=*") && l.includes("SLOT $x ours"));
  check("the probe classifies on the emos.system stamp", !!line);
  check("...and on ramoops, so pre-stamp emOS images are not read as stock",
        !!line && line.includes("ramoops.mem_address=0x44400000"));
  // The bare key would match a stock image that happened to carry ramoops at
  // some other address; reading stock as ours is the error that overwrites it.
  check("...by full address, not the bare ramoops key",
        !!line && !/ramoops\.mem_address=\*/.test(line));
}

console.log(fails ? "\nFAILED" : "\nall ok");
process.exit(fails ? 1 : 0);
