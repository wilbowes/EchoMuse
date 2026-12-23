// i18n.js — interface language for the dashboard and the sign-in page.
//
// The dashboard writes its text in English, inline, across ~12k lines of
// JSX. Rather than thread a t() call through every one of them, this layer
// translates what React has rendered: it walks the DOM once, then follows a
// MutationObserver, and swaps each text node and each human-facing attribute
// (title, placeholder, aria-label, alt) for its entry in the catalogue of the
// chosen language (static/i18n-<lang>.js, which registers itself through
// EM_I18N.register).
//
// Why this is safe next to React: React keeps a reference to each text node
// and writes nodeValue on update. When it does, the observer sees the new
// English, remembers it as the node's source and translates it again. The
// English source of every node is kept, so switching back to English is a
// re-render of the originals, not a reverse lookup.
//
// What is deliberately left in English:
//   - the wizard transcript and any .em-console (logs are pasted into issues,
//     and a maintainer must be able to read them),
//   - the xterm shell, code/pre/kbd/samp, inputs and textareas (user data),
//   - anything inside an element marked data-no-i18n.
//
// A string with no entry stays English: a missing translation degrades to
// the original, never to an empty label.
//
// Where the language is chosen: Settings → Account, per account, kept in
// this browser (see "Where the choice lives" below). The sign-in page has a
// small language menu of its own for this browser's default. Nothing is
// stored on the controller, and nothing here changes what the server sends.
// Only the catalogue in use is downloaded.
(function () {
  'use strict';

  // Where the choice lives. Everything is in this browser's localStorage:
  //   em-lang                 this browser's default (the sign-in page's button)
  //   em-lang-user:<name>     one account's own choice (Settings → Account);
  //                           absent means "Automatic": follow the default
  //   em-lang-last-user       who signed in last, so the first paint after a
  //                           reload is already in their language
  var STORAGE_KEY = 'em-lang';
  var USER_KEY = 'em-lang-user:';
  var LAST_USER_KEY = 'em-lang-last-user';
  // Each language other than English has a catalogue, static/i18n-<code>.js,
  // loaded only when that language is in use. Names are each language's own.
  var NAMES = {
    en: 'English', fr: 'Français', es: 'Español', de: 'Deutsch',
    it: 'Italiano', pt: 'Português', ru: 'Русский', uk: 'Українська',
    pl: 'Polski', nl: 'Nederlands', ro: 'Română', el: 'Ελληνικά'
  };
  var SUPPORTED = Object.keys(NAMES);
  var ATTRS = ['title', 'placeholder', 'aria-label', 'alt'];
  var SKIP_SELECTOR = '.xterm, .em-console, script, style, textarea, code, pre, kbd, samp, [data-no-i18n], [contenteditable="true"]';

  var catalogues = {};          // lang -> { exact: Map, patterns: [{re, out}] }
  var currentUser = null;       // username of the dashboard session, once known
  var lang = 'en';
  var cache = new Map();        // source string -> translated (current lang)
  var textSource = new WeakMap();   // Text node -> { src, out }
  var attrSource = new WeakMap();   // Element -> { attr: { src, out } }
  var observer = null;
  var listeners = [];

  function store(key, value) {
    try {
      if (value === null) localStorage.removeItem(key); else localStorage.setItem(key, value);
    } catch (e) { /* private mode */ }
  }
  function read(key) {
    try { return localStorage.getItem(key); } catch (e) { return null; }
  }
  function valid(l) { return !!l && SUPPORTED.indexOf(l) !== -1; }

  function browserDefault() {
    var saved = read(STORAGE_KEY);
    if (valid(saved)) return saved;
    // The browser's preferred languages in order; the first we have wins.
    var prefs = (navigator.languages && navigator.languages.length)
      ? navigator.languages : [navigator.language || 'en'];
    for (var i = 0; i < prefs.length; i++) {
      var code = String(prefs[i] || '').toLowerCase().split(/[-_]/)[0];
      if (valid(code)) return code;
    }
    return 'en';
  }

  // An account's own choice, or null for "Automatic".
  function userPref(name) {
    var p = name ? read(USER_KEY + name) : null;
    return valid(p) ? p : null;
  }

  function effectiveLang() {
    return userPref(currentUser) || browserDefault();
  }

  // Only a signed-in page has an account; the sign-in page never does.
  function signedIn() {
    return !!read('em_token') && !document.getElementById('form-login');
  }

  if (signedIn()) currentUser = read(LAST_USER_KEY);
  lang = effectiveLang();

  function escapeRe(s) { return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'); }

  // Catalogue entries: "English text": "Texte français". An entry whose key
  // has {0}, {1}… holes is a pattern; the holes may move in the translation.
  function compile(dict) {
    var exact = new Map();
    var folded = new Map();   // lower-cased key -> translation, for case variants
    var patterns = [];
    Object.keys(dict).forEach(function (key) {
      var out = dict[key];
      if (!out) return;
      var k = normalise(key);
      if (/\{\d+\}/.test(k)) {
        var order = [];
        var src = k.split(/(\{\d+\})/).map(function (part) {
          var m = /^\{(\d+)\}$/.exec(part);
          if (m) { order.push(+m[1]); return '([\\s\\S]*?)'; }
          return escapeRe(part);
        }).join('');
        patterns.push({ re: new RegExp('^' + src + '$'), order: order, out: out,
                        weight: k.replace(/\{\d+\}/g, '').length });
      } else {
        exact.set(k, out);
        if (!folded.has(k.toLowerCase())) folded.set(k.toLowerCase(), out);
      }
    });
    // Most specific first: the pattern with the most literal text wins.
    patterns.sort(function (a, b) { return b.weight - a.weight; });
    return { exact: exact, folded: folded, patterns: patterns };
  }

  // The dashboard prints some labels in another case than their source
  // ('Idle' as IDLE, tab ids as 'status' under CSS uppercase). Match those
  // case-blind and give the translation the case the page used.
  function caseVariant(cat, core) {
    var hit = cat.folded.get(core.toLowerCase());
    if (hit === undefined) return null;
    if (core === core.toUpperCase()) return hit.toUpperCase();
    if (core === core.toLowerCase()) return hit.toLowerCase();
    return hit;
  }

  function normalise(s) { return s.replace(/\s+/g, ' ').trim(); }

  function lookup(core) {
    var cat = catalogues[lang];
    if (!cat) return null;
    var hit = cat.exact.get(core);
    if (hit !== undefined) return hit;
    // Only short labels: a sentence in another case is a different string.
    if (core.length <= 40) {
      var v = caseVariant(cat, core);
      if (v !== null) return v;
    }
    for (var i = 0; i < cat.patterns.length; i++) {
      var p = cat.patterns[i];
      var m = p.re.exec(core);
      if (!m) continue;
      var values = {};
      p.order.forEach(function (n, idx) { values[n] = m[idx + 1]; });
      // A hole's own content may itself be a translatable phrase.
      return p.out.replace(/\{(\d+)\}/g, function (_, n) {
        var v = values[n] === undefined ? '' : values[n];
        var inner = v && /[A-Za-z]{2}/.test(v) ? cat.exact.get(normalise(v)) : undefined;
        return inner !== undefined ? inner : v;
      });
    }
    return null;
  }

  // Translate one string, keeping its surrounding whitespace.
  function translate(str) {
    if (lang === 'en' || !str || !/[A-Za-z]/.test(str)) return str;
    if (cache.has(str)) return cache.get(str);
    var lead = /^\s*/.exec(str)[0];
    var trail = /\s*$/.exec(str)[0];
    var core = normalise(str);
    var out = lookup(core);
    var result = out === null ? str : lead + out + trail;
    if (cache.size > 5000) cache.clear();
    cache.set(str, result);
    return result;
  }

  function skipped(el) {
    return !!(el && el.closest && el.closest(SKIP_SELECTOR));
  }

  function doText(node) {
    var rec = textSource.get(node);
    var current = node.nodeValue;
    // Our own write coming back through the observer: nothing to do.
    if (rec && current === rec.out) return;
    // New node, or React wrote fresh English into it.
    var src = current;
    var out = translate(src);
    textSource.set(node, { src: src, out: out });
    if (out !== current) node.nodeValue = out;
    maybeAccountHeading(node, src);
  }

  function doAttrs(el) {
    var recs = attrSource.get(el);
    for (var i = 0; i < ATTRS.length; i++) {
      var a = ATTRS[i];
      if (!el.hasAttribute(a)) continue;
      var current = el.getAttribute(a);
      var rec = recs && recs[a];
      if (rec && current === rec.out) continue;
      var out = translate(current);
      if (!recs) { recs = {}; attrSource.set(el, recs); }
      recs[a] = { src: current, out: out };
      if (out !== current) el.setAttribute(a, out);
    }
    // Buttons drawn as <input type="button" value="…">.
    if (el.tagName === 'INPUT' && /^(button|submit|reset)$/i.test(el.type) && el.value) {
      var r = recs && recs.value;
      if (!(r && el.value === r.out)) {
        var o = translate(el.value);
        if (!recs) { recs = {}; attrSource.set(el, recs); }
        recs.value = { src: el.value, out: o };
        if (o !== el.value) el.value = o;
      }
    }
  }

  function walk(root) {
    if (!root) return;
    if (root.nodeType === 3) {
      if (!skipped(root.parentElement)) doText(root);
      return;
    }
    if (root.nodeType !== 1 && root.nodeType !== 11) return;
    if (root.nodeType === 1 && skipped(root)) return;
    if (root.nodeType === 1) doAttrs(root);
    var tw = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, {
      acceptNode: function (n) {
        if (n.nodeType === 1 && n.matches(SKIP_SELECTOR)) return NodeFilter.FILTER_REJECT;
        return NodeFilter.FILTER_ACCEPT;
      }
    });
    var n;
    while ((n = tw.nextNode())) {
      if (n.nodeType === 3) doText(n); else doAttrs(n);
    }
  }

  // Put every node back to its English source (used when leaving a language).
  function restore(root) {
    var tw = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
    var n;
    while ((n = tw.nextNode())) {
      if (n.nodeType === 3) {
        var rec = textSource.get(n);
        if (rec && n.nodeValue === rec.out && rec.src !== rec.out) n.nodeValue = rec.src;
        textSource.delete(n);
      } else {
        var recs = attrSource.get(n);
        if (!recs) continue;
        Object.keys(recs).forEach(function (a) {
          var r = recs[a];
          if (a === 'value') { if (n.value === r.out) n.value = r.src; }
          else if (n.getAttribute(a) === r.out) n.setAttribute(a, r.src);
        });
        attrSource.delete(n);
      }
    }
  }

  function onMutations(list) {
    for (var i = 0; i < list.length; i++) {
      var m = list[i];
      if (m.type === 'characterData') {
        if (!skipped(m.target.parentElement)) doText(m.target);
      } else if (m.type === 'attributes') {
        if (!skipped(m.target)) doAttrs(m.target);
      } else {
        for (var j = 0; j < m.addedNodes.length; j++) walk(m.addedNodes[j]);
      }
    }
  }

  var originalTitle = null;
  function applyTitle() {
    if (originalTitle === null) originalTitle = document.title;
    document.title = translate(originalTitle);
  }

  function start() {
    document.documentElement.setAttribute('lang', lang);
    applyTitle();
    walk(document.body);
    if (!observer) {
      observer = new MutationObserver(onMutations);
      observer.observe(document.body, {
        childList: true, subtree: true, characterData: true,
        attributes: true, attributeFilter: ATTRS.concat(['value'])
      });
    }
  }

  // Catalogues sit beside this script: static/i18n-<code>.js, resolved from
  // this script's own URL so it also works under an ingress path.
  var SELF = (document.currentScript && document.currentScript.src) || '';
  var requested = {};
  function loadCatalogue(code) {
    if (code === 'en' || catalogues[code] || requested[code] || !SELF) return;
    requested[code] = true;
    var url = SELF.replace(/i18n\.js(\?.*)?$/, 'i18n-' + code + '.js');
    if (document.readyState === 'loading' && typeof document.write === 'function') {
      // While the page is still being parsed, a written script runs before
      // the dashboard bundle, so the first render is already translated.
      document.write('<script src="' + url + '"><\/script>');
      return;
    }
    var s = document.createElement('script');
    s.src = url;
    s.onerror = function () { requested[code] = false; };
    document.head.appendChild(s);
  }
  loadCatalogue(lang);

  // Show the page in `next`, without recording anything.
  function apply(next) {
    if (!valid(next) || next === lang) return;
    loadCatalogue(next);
    if (document.body) restore(document.body);
    lang = next;
    cache.clear();
    if (document.body) start();
    listeners.forEach(function (fn) { try { fn(lang); } catch (e) { /* ignore */ } });
  }

  // Record a choice where it belongs, then show it. On a signed-in page it is
  // that account's own; on the sign-in page, this browser's default. null
  // ("Automatic") clears the account's choice.
  function setLang(next) {
    if (next !== null && !valid(next)) return;
    if (signedIn() && currentUser) store(USER_KEY + currentUser, next);
    else if (next !== null) store(STORAGE_KEY, next);
    apply(effectiveLang());
  }

  // Which account this dashboard session is. The token is the dashboard's
  // own; /api/auth/me is relative so it also resolves under HA ingress.
  function resolveUser() {
    var token = read('em_token');
    if (!token || !signedIn() || typeof fetch !== 'function') return;
    fetch('api/auth/me', { headers: { Authorization: 'Bearer ' + token } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (me) {
        if (!me || me.id === undefined || me.id === null) return;
        currentUser = String(me.id);
        currentUserName = me.username || '';
        store(LAST_USER_KEY, currentUser);
        apply(effectiveLang());
        paintSettings();
      })
      .catch(function () { /* the dashboard reports a dead session itself */ });
  }
  var currentUserName = '';

  window.EM_I18N = {
    supported: SUPPORTED.slice(),
    get lang() { return lang; },
    // The signed-in account's choice ('fr', 'en') or null for Automatic.
    get userChoice() { return userPref(currentUser); },
    setLang: setLang,
    // For code that builds a string outside the DOM (confirm(), alert()).
    t: translate,
    register: function (code, dict) {
      catalogues[code] = compile(dict);
      cache.clear();
      // The page may already have been walked while this catalogue was on
      // its way (a language picked at runtime): those nodes are recorded as
      // untranslated, so forget them and walk again.
      if (code === lang && document.body) { restore(document.body); start(); }
    },
    onChange: function (fn) {
      listeners.push(fn);
      return function () { listeners = listeners.filter(function (f) { return f !== fn; }); };
    },
    // For whoever extends a catalogue: the English text on screen right now
    // that has no entry. Run it from the browser console on each screen.
    untranslated: function () {
      var out = new Set();
      var tw = document.createTreeWalker(document.body, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
      var n;
      function check(src, label) {
        if (src && /[A-Za-z]{2}/.test(src) && lookup(normalise(src)) === null) out.add(label + normalise(src));
      }
      while ((n = tw.nextNode())) {
        if (n.nodeType === 3) {
          if (skipped(n.parentElement)) continue;
          var rec = textSource.get(n);
          if (rec && rec.src === rec.out) check(rec.src, '');
        } else {
          if (skipped(n)) continue;
          var recs = attrSource.get(n) || {};
          Object.keys(recs).forEach(function (a) {
            if (recs[a].src === recs[a].out) check(recs[a].src, '@' + a + ': ');
          });
        }
      }
      return Array.from(out);
    }
  };

  // Browser dialogs are not in the DOM: translate their text on the way in.
  ['alert', 'confirm', 'prompt'].forEach(function (name) {
    var orig = window[name];
    if (typeof orig !== 'function') return;
    window[name] = function (msg) {
      var args = Array.prototype.slice.call(arguments);
      if (typeof msg === 'string') args[0] = translate(msg);
      return orig.apply(window, args);
    };
  });

  // ── Settings → Account: "Interface language" ─────────────────────────────
  //
  // The Account tab is React's. Its first line is "Change Password · <name>";
  // the block it sits in is the tab's content. The language setting is added
  // at the END of that block: React only inserts before its own nodes and
  // removes them by reference, so a trailing node of ours is left alone, and
  // it goes away with the block when the tab is left. Its text is written in
  // the page's language by paintSettings(), so the translator skips it.
  var SETTINGS_TEXT = {
    en: { title: 'Interface language', auto: 'Automatic (browser language)',
          help: 'Your own account’s choice, remembered in this browser.' },
    fr: { title: 'Langue de l’interface', auto: 'Automatique (langue du navigateur)',
          help: 'Propre à votre compte, et mémorisée dans ce navigateur.' },
    es: { title: 'Idioma de la interfaz', auto: 'Automático (idioma del navegador)',
          help: 'Propio de tu cuenta y guardado en este navegador.' },
    de: { title: 'Sprache der Oberfläche', auto: 'Automatisch (Browsersprache)',
          help: 'Gilt für Ihr Konto und wird in diesem Browser gespeichert.' },
    it: { title: 'Lingua dell’interfaccia', auto: 'Automatica (lingua del browser)',
          help: 'Propria del tuo account e memorizzata in questo browser.' },
    pt: { title: 'Idioma da interface', auto: 'Automático (idioma do navegador)',
          help: 'Própria da sua conta e salva neste navegador.' },
    ru: { title: 'Язык интерфейса', auto: 'Автоматически (язык браузера)',
          help: 'Выбор для вашей учётной записи, сохраняется в этом браузере.' },
    uk: { title: 'Мова інтерфейсу', auto: 'Автоматично (мова браузера)',
          help: 'Вибір для вашого облікового запису, зберігається в цьому браузері.' },
    pl: { title: 'Język interfejsu', auto: 'Automatycznie (język przeglądarki)',
          help: 'Wybór dla Twojego konta, zapamiętany w tej przeglądarce.' },
    nl: { title: 'Taal van de interface', auto: 'Automatisch (browsertaal)',
          help: 'Geldt voor uw account en wordt in deze browser onthouden.' },
    ro: { title: 'Limba interfeței', auto: 'Automat (limba browserului)',
          help: 'Specifică contului dvs. și memorată în acest browser.' },
    el: { title: 'Γλώσσα διεπαφής', auto: 'Αυτόματα (γλώσσα του προγράμματος περιήγησης)',
          help: 'Ισχύει για τον λογαριασμό σας και αποθηκεύεται σε αυτό το πρόγραμμα περιήγησης.' }
  };
  var ACCOUNT_HEADING = 'Change Password ·';

  function maybeAccountHeading(textNode, src) {
    if (normalise(src) !== ACCOUNT_HEADING) return;
    var block = textNode.parentElement && textNode.parentElement.parentElement;
    if (block) setTimeout(function () { injectSettings(block); }, 0);
  }

  // Each language under its own name, so a reader finds theirs in any page
  // language; "Automatic" first where offered (its text is painted later).
  function addLanguageOptions(sel, withAuto) {
    var list = (withAuto ? ['auto'] : []).concat(SUPPORTED);
    list.forEach(function (code) {
      var opt = document.createElement('option');
      opt.value = code;
      opt.textContent = code === 'auto' ? '' : NAMES[code];
      if (code !== 'auto') opt.lang = code;
      sel.appendChild(opt);
    });
  }

  function injectSettings(block) {
    if (!block.isConnected || block.querySelector('[data-em-lang-setting]')) return;
    var wrap = document.createElement('div');
    wrap.setAttribute('data-em-lang-setting', '');
    wrap.setAttribute('data-no-i18n', '');
    wrap.style.cssText = 'margin-top:var(--space-16,32px);padding-top:var(--space-10,20px);' +
      'border-top:1px solid var(--border,#b8b4ac);';
    var head = document.createElement('div');
    head.className = 'em-lang-title';
    head.style.cssText = 'font-family:var(--font-mono);font-size:var(--fs-xs);color:var(--muted);' +
      'text-transform:uppercase;letter-spacing:var(--tracking-heading);margin-bottom:var(--space-6,12px);';
    var sel = document.createElement('select');
    sel.className = 'em-inset em-input';
    sel.style.cssText = 'width:100%;padding:var(--space-3,6px) var(--space-4,8px);';
    addLanguageOptions(sel, true);
    sel.addEventListener('change', function () {
      setLang(sel.value === 'auto' ? null : sel.value);
      paintSettings();
    });
    var help = document.createElement('div');
    help.className = 'em-field__help em-lang-help';
    help.style.marginTop = 'var(--space-4,8px)';
    wrap.appendChild(head);
    wrap.appendChild(sel);
    wrap.appendChild(help);
    block.appendChild(wrap);
    paintSettings();
  }

  function paintSettings() {
    var wrap = document.querySelector('[data-em-lang-setting]');
    if (!wrap) return;
    var t = SETTINGS_TEXT[lang] || SETTINGS_TEXT.en;
    var name = currentUserName ? ' · ' + currentUserName : '';
    wrap.querySelector('.em-lang-title').textContent = t.title + name;
    var sel = wrap.querySelector('select');
    sel.setAttribute('aria-label', t.title);
    sel.options[0].textContent = t.auto;
    sel.value = userPref(currentUser) || 'auto';
    // Without a known account the choice could not be kept as anyone's.
    sel.disabled = !currentUser;
    wrap.querySelector('.em-lang-help').textContent = t.help;
  }

  // ── Sign-in page: a small language menu ──────────────────────────────────
  //
  // Before signing in there is no account to keep a choice for, so the
  // sign-in page gets a menu of its own that sets this browser's default.
  // Fixed in the bottom-right corner, outside any page structure.
  function ensureToggle() {
    if (signedIn() || document.querySelector('[data-em-lang-toggle]')) return;
    var sel = document.createElement('select');
    sel.setAttribute('data-em-lang-toggle', 'floating');
    sel.setAttribute('data-no-i18n', '');
    // The dashboard's tokens where they exist; the sign-in page has none of
    // them, so each falls back to the light theme's value.
    sel.style.cssText = 'position:fixed;right:14px;bottom:14px;z-index:2147483000;' +
      'padding:4px 6px;border-radius:6px;cursor:pointer;' +
      'background:var(--surface,#d8d4cc);border:1px solid var(--border,#b8b4ac);' +
      'color:var(--text2,#4a4844);font-family:var(--font-mono,monospace);font-size:11px;';
    addLanguageOptions(sel, false);
    function paint() {
      sel.value = lang;
      var label = (SETTINGS_TEXT[lang] || SETTINGS_TEXT.en).title;
      sel.title = label;
      sel.setAttribute('aria-label', label);
    }
    sel.addEventListener('change', function () { setLang(sel.value); });
    window.EM_I18N.onChange(paint);
    paint();
    document.body.appendChild(sel);
  }

  document.documentElement.setAttribute('lang', lang);
  function boot() {
    start();
    resolveUser();
    // The sign-in page's own script decides which form shows; let it run.
    setTimeout(ensureToggle, 300);
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
