// Tests for escrowKind() in dashboard.jsx — whether the image the emOS flow's
// escrow read is Amazon's or ours, which decides the file's name and message.
//
//     node controller/tests/escrow_kind.test.mjs
//
// Source extraction rather than import, for the reason the other dashboard
// tests give: the dashboard compiles to one classic script.
//
// On amonet v1 the escrow reads other-boot with no stock check. A second run
// on the same Echo read the first run's emOS and saved it as
// echomuse-stock-boot-*.img with "KEEP IT ... the recovery image", so the
// operator was told the wrong file was their way back to FireOS (traced
// 2026-12-04).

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

const isOurBootImage = eval(`(${liftFunction("isOurBootImage")})`);
const escrowKind = eval(`(${liftFunction("escrowKind")})`);

let fails = 0;
function check(what, cond) {
  if (!cond) { console.error(`FAIL ${what}`); fails++; }
  else console.log(`ok   ${what}`);
}

// A boot image header with `cmdline` in its field (64..575), then padding.
function image(cmdline, { terminate = true, size = 4096 } = {}) {
  const b = new Uint8Array(size);
  b.set([..."ANDROID!"].map(c => c.charCodeAt(0)), 0);
  const bytes = [...cmdline].map(c => c.charCodeAt(0)).slice(0, terminate ? 511 : 512);
  b.set(bytes, 64);
  if (!terminate) b.fill(0x41, 64 + bytes.length, 576);
  return b;
}

const STOCK = "console=tty0 console=ttyMT0,921600n1 androidboot.hardware=mt8163 "
            + "bootopt=64S3,32N2,64N2 androidboot.selinux=enforce";

check("a stock image is stock", escrowKind(image(STOCK)) === "stock");
check("a stamped emOS image is ours",
  escrowKind(image(STOCK + " emos.system=/dev/block/mmcblk0p13")) === "ours");
check("an unstamped emOS image (ramoops address only) is ours",
  escrowKind(image(STOCK + " ramoops.mem_address=0x44400000")) === "ours");

// The field ends at the first NUL: bytes after it are not the cmdline.
const afterNul = image(STOCK);
afterNul.set([..." emos.system=x"].map(c => c.charCodeAt(0)), 64 + STOCK.length + 1);
check("a marker after the terminator is not read", escrowKind(afterNul) === "stock");

// A marker in the kernel or ramdisk past byte 576 is not the cmdline.
const late = image(STOCK);
late.set([..."emos.system="].map(c => c.charCodeAt(0)), 2048);
check("a marker outside the field is not read", escrowKind(late) === "stock");

// A full field with no NUL is read to its end.
check("an unterminated full field is still read",
  escrowKind(image("emos.system=/dev/block/mmcblk0p13 " + "x".repeat(600),
                   { terminate: false })) === "ours");

check("too short for the field reads as stock", escrowKind(new Uint8Array(100)) === "stock");
check("nothing reads as stock", escrowKind(null) === "stock");

// The naming the escrow does with it.
const body = liftFunction("runEscrowBoot");
check("the escrow names an emOS read echomuse-emos-boot",
  body.includes("escrowKind(ref) === 'ours'") && body.includes("escrowFileName('echomuse-emos-boot', serial, md5)"));
check("the escrow still names a stock read echomuse-stock-boot",
  body.includes("escrowFileName('echomuse-stock-boot', serial, md5)"));

process.exit(fails ? 1 : 0);
