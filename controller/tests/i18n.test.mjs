// The interface language: which one a page starts in, where a choice is
// kept, how text is looked up, and that every catalogue is well formed.
//
//     node controller/tests/i18n.test.mjs
//
// Loads the real static/i18n.js and its static/i18n-<code>.js catalogues into a sandbox with a
// minimal browser surface. The DOM walk itself is not driven here (no DOM);
// what is checked is every decision it rests on.

import { readFileSync, readdirSync } from "fs";
import { fileURLToPath } from "url";
import { dirname, join } from "path";
import vm from "vm";

const HERE = dirname(fileURLToPath(import.meta.url));
const STATIC = join(HERE, "..", "static");
const engine = readFileSync(join(STATIC, "i18n.js"), "utf8");
const french = readFileSync(join(STATIC, "i18n-fr.js"), "utf8");
const catalogues = Object.fromEntries(readdirSync(STATIC)
  .map((f) => f.match(/^i18n-([a-z]{2})\.js$/)).filter(Boolean)
  .map((m) => [m[1], readFileSync(join(STATIC, m[0]), "utf8")]));
const jsx = readFileSync(join(STATIC, "dashboard.jsx"), "utf8");

let failures = 0;
function check(name, cond, detail) {
  if (cond) return;
  failures++;
  console.error(`FAIL: ${name}${detail !== undefined ? `\n      ${detail}` : ""}`);
}

// A page: `store` is localStorage, `browser` the browser's language,
// `signInPage` whether the sign-in form is on it.
function load({ store = {}, browser = "en-GB", languages = null, signInPage = false } = {}) {
  const data = new Map(Object.entries(store));
  const ctx = {
    localStorage: {
      getItem: (k) => (data.has(k) ? data.get(k) : null),
      setItem: (k, v) => data.set(k, String(v)),
      removeItem: (k) => data.delete(k),
    },
    navigator: { languages: languages || [browser], language: (languages || [browser])[0] },
    document: {
      readyState: "loading",          // boot() waits: there is no DOM here
      addEventListener() {},
      documentElement: { setAttribute() {} },
      getElementById: (id) => (signInPage && id === "form-login" ? {} : null),
      body: null,
      title: "",
    },
    setTimeout() {},
  };
  ctx.window = ctx;
  vm.createContext(ctx);
  vm.runInContext(engine, ctx);
  vm.runInContext(french, ctx);
  return { i18n: ctx.EM_I18N, data };
}

// ── Which language a page starts in ─────────────────────────────────────────

check("a French browser starts in French", load({ browser: "fr-FR" }).i18n.lang === "fr");
check("a German browser starts in German", load({ browser: "de-DE" }).i18n.lang === "de");
check("a regional variant maps to its language", load({ browser: "fr-CA" }).i18n.lang === "fr"
      && load({ browser: "de-AT" }).i18n.lang === "de" && load({ browser: "pt-BR" }).i18n.lang === "pt");
check("an unsupported browser language starts in English", load({ browser: "ja-JP" }).i18n.lang === "en");
check("the first supported browser language wins",
      load({ languages: ["ja-JP", "uk-UA", "fr-FR"] }).i18n.lang === "uk");
check("the browser default, once chosen, beats the browser's language",
      load({ browser: "fr-FR", store: { "em-lang": "en" } }).i18n.lang === "en");
check("an unknown stored language is ignored",
      load({ browser: "fr-FR", store: { "em-lang": "xx" } }).i18n.lang === "fr");

const signedIn = { "em_token": "t", "em-lang-last-user": "7", "em-lang-user:7": "en" };
check("a signed-in page starts in its account's language",
      load({ browser: "fr-FR", store: signedIn }).i18n.lang === "en");
check("an account's choice does not leak onto the sign-in page",
      load({ browser: "fr-FR", store: signedIn, signInPage: true }).i18n.lang === "fr");
check("another account's choice is not used",
      load({ browser: "fr-FR", store: { ...signedIn, "em-lang-last-user": "8" } }).i18n.lang === "fr");

// ── Where a choice is kept ──────────────────────────────────────────────────

{
  const { i18n, data } = load({ browser: "fr-FR", signInPage: true });
  i18n.setLang("en");
  check("the sign-in page sets this browser's default", data.get("em-lang") === "en");
  check("the sign-in page writes no account's choice",
        [...data.keys()].every((k) => !k.startsWith("em-lang-user:")));
  check("the sign-in page switches at once", i18n.lang === "en");
}

{
  const { i18n, data } = load({ browser: "fr-FR", store: { "em_token": "t", "em-lang-last-user": "7" } });
  check("no choice yet reads as Automatic", i18n.userChoice === null);
  let heard = null;
  i18n.onChange((l) => { heard = l; });
  i18n.setLang("en");
  check("Settings → Account keeps the account's choice", data.get("em-lang-user:7") === "en");
  check("…and leaves the browser default alone", !data.has("em-lang"));
  check("…and switches at once", i18n.lang === "en" && heard === "en");
  check("…and reads back as that account's choice", i18n.userChoice === "en");
  i18n.setLang(null);
  check("Automatic clears the account's choice", !data.has("em-lang-user:7"));
  check("…and follows the browser again", i18n.lang === "fr" && heard === "fr");
  i18n.setLang("xx");
  check("an unsupported language is refused", i18n.lang === "fr" && !data.has("em-lang-user:7"));
}

// ── Lookup ──────────────────────────────────────────────────────────────────

{
  const { i18n } = load({ browser: "fr-FR" });
  const t = i18n.t;
  check("an exact entry is translated", t("Settings") === "Réglages", t("Settings"));
  check("surrounding whitespace is kept", t("  Settings ") === "  Réglages ", JSON.stringify(t("  Settings ")));
  check("inner whitespace is collapsed for the lookup", t("Change\n   Password ·") === t("Change Password ·"));
  check("a label under CSS uppercase keeps its case", t("SETTINGS") === "RÉGLAGES", t("SETTINGS"));
  check("a pattern moves its hole", t("Kitchen status") === "État de Kitchen", t("Kitchen status"));
  check("a hole that has an entry of its own is translated too",
        t("Settings status") === "État de Réglages", t("Settings status"));
  check("a string with no entry is left as it is", t("Kitchen 42") === "Kitchen 42");
  check("text that is not a string passes through", t("") === "");
  i18n.setLang("en");
  check("English is the source, so nothing is rewritten", t("Settings") === "Settings");
}

// ── The catalogues ──────────────────────────────────────────────────────────

function registered(src) {
  let dict = null;
  vm.runInNewContext(src, { EM_I18N: { register: (_, d) => { dict = d; } } });
  return dict;
}

const frenchKeys = new Set(Object.keys(registered(french) || {}));
for (const [code, src] of Object.entries(catalogues)) {
  const dict = registered(src);
  check(`i18n-${code}.js registers a catalogue`, dict && typeof dict === "object");
  const keys = Object.keys(dict || {});
  const written = (src.match(/^\s*"(?:[^"\\]|\\.)*"\s*:/gm) || []).length;
  check(`${code}: no key is written twice (a later one would silently win)`, written === keys.length,
        `${written} written, ${keys.length} kept`);
  for (const k of keys) {
    const v = dict[k];
    if (typeof v !== "string" || !v.trim()) { check(`${code}: a translation for ${JSON.stringify(k)}`, false); continue; }
    const holes = new Set(k.match(/\{\d+\}/g) || []);
    for (const h of v.match(/\{\d+\}/g) || []) {
      check(`${code}: ${JSON.stringify(k)}: ${h} in the translation exists in the key`, holes.has(h), v);
    }
    check(`${code}: ${JSON.stringify(k)}: key has no outer whitespace`, k === k.trim());
    // French is the reference: a key no other catalogue knows is a typo
    // that would never match the page.
    if (code !== "fr") check(`${code}: ${JSON.stringify(k)} is a key the French catalogue has`, frenchKeys.has(k));
  }
}

{
  const { i18n } = load();
  for (const code of i18n.supported) {
    if (code !== "en") check(`a catalogue file exists for ${code}`, code in catalogues);
  }
  for (const code of Object.keys(catalogues)) {
    check(`i18n-${code}.js is a language the menu offers`, i18n.supported.includes(code));
  }
}
// The Account setting is placed after the heading React renders for the
// Account tab. If that heading's text changes, the setting silently stops
// appearing: hold the two together.
check("dashboard.jsx still renders the Account heading i18n.js looks for",
      jsx.includes("Change Password · {username}") && engine.includes("'Change Password ·'"));

if (failures) {
  console.error(`\n${failures} check(s) failed`);
  process.exit(1);
}
console.log("i18n: all checks passed");
