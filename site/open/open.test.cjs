"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const read = (name) => fs.readFileSync(path.join(__dirname, name), "utf8");
const html = read("index.html");
const strings = new vm.Script(read("strings.js"));
const script = new vm.Script(read("open.js"));
const pageURL = "https://honorens.github.io/tunvi/open/";
const android = "Mozilla/5.0 (Linux; Android 14) Chrome/130 Mobile";
const iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari";

function translations() {
  const window = {};
  strings.runInNewContext({ window });
  return JSON.parse(JSON.stringify(window.translations));
}

function load(suffix, { blockOpen, blockDownload, languages = ["en"], agent = android, touch = 5, dark = true } = {}) {
  let url = new URL(pageURL + suffix);
  const attempts = [], blobs = [], copies = [], downloads = [], revoked = [];
  let timers = [];
  const element = () => {
    const listeners = {}, classes = new Set(), label = { textContent: "" };
    return {
      hidden: false, textContent: "", dataset: {}, attributes: {}, label,
      addEventListener: (name, listener) => { listeners[name] = listener; },
      setAttribute(name, value) { this.attributes[name] = value; },
      querySelector: () => label,
      fire: (name) => listeners[name]?.(),
      classList: {
        toggle: (name, on) => on ? classes.add(name) : classes.delete(name),
        contains: (name) => classes.has(name),
      },
    };
  };
  const elements = Object.fromEntries([...html.matchAll(/\bid="([^"]+)"/g)].map((match) => [match[1], element()]));
  const root = element(), page = element(), window = element();
  const context = {
    window,
    document: {
      ...page,
      documentElement: root,
      visibilityState: "visible",
      getElementById: (id) => elements[id] ?? assert.fail(`no element #${id}`),
      querySelector: () => ({}),
      createElement(tag) {
        assert.equal(tag, "a");
        return {
          click() {
            downloads.push({ href: this.href, filename: this.download });
            if (blockDownload) throw new Error("Downloads disabled");
          },
        };
      },
    },
    navigator: {
      languages, userAgent: agent, maxTouchPoints: touch,
      clipboard: { writeText: async (text) => { copies.push(text); } },
    },
    matchMedia: () => ({ matches: dark, addListener() {} }),
    atob,
    Blob,
    URL: {
      createObjectURL(blob) {
        blobs.push(blob);
        return `blob:opaque-${blobs.length}`;
      },
      revokeObjectURL: (target) => revoked.push(target),
    },
    setTimeout: (callback) => timers.push(callback),
    clearTimeout: (id) => { delete timers[id - 1]; },
    location: {
      get hash() { return url.hash; },
      assign(target) {
        attempts.push(target);
        if (blockOpen) throw new Error("App links disabled");
      },
    },
  };
  vm.createContext(context);
  strings.runInContext(context);
  context.translations = window.translations;
  script.runInContext(context);
  return {
    get href() { return url.href; },
    changeHash(hash) {
      url.hash = hash;
      window.fire("hashchange");
    },
    pass() {
      const due = timers;
      timers = [];
      due.forEach((callback) => callback());
    },
    hide() {
      context.document.visibilityState = "hidden";
      page.fire("visibilitychange");
    },
    ...elements, root, attempts, blobs, copies, downloads, revoked,
  };
}

test("static page is referrer-free, with only local assets and fixed links", () => {
  assert.ok(html.includes(`Content-Security-Policy" content="default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'"`));
  assert.match(html, /name="referrer" content="no-referrer"/);
  assert.match(html, /<button id="open" type="button" hidden>/);
  assert.doesNotMatch(html, /\bstyle=|\bon[a-z]+=/);
  assert.deepEqual([...html.matchAll(/\b(?:src|href)="([^"]+)"/g)].map((match) => match[1]), [
    "./icon.png",
    "./open.css",
    "./strings.js",
    "./tunnel.js",
    "./open.js",
    "https://github.com/honorens/tunvi/releases/latest",
  ]);
  assert.match(html, /rel="noopener noreferrer"/);
  const workflow = fs.readFileSync(path.join(__dirname, "../../.github/workflows/pages.yml"), "utf8");
  for (const [, name] of html.matchAll(/"\.\/([^"]+)"/g)) assert.ok(workflow.includes(name), `${name} is not published`);
});

test("old browsers understand the page", () => {
  for (const name of ["open.js", "tunnel.js", "strings.js"]) {
    assert.doesNotMatch(read(name), /\?\.[a-z([]|\?\?|catch \{|\d_\d|\breplaceAll\b|\bhasOwn\b|\.at\(|\.\.\.\w+[,\s]*\}/, name);
  }
  assert.doesNotMatch(read("open.css"), /\b(?:clamp|min|max|color-mix)\(|\binset(?:-inline)?[\w-]*:|rgb\([^)]*\//);
});

test("the page speaks the languages of the app", () => {
  const all = translations();
  const locales = fs.readdirSync(path.join(__dirname, "../../internal/gui/locales")).map((name) => path.parse(name).name);
  assert.deepEqual(Object.keys(all).sort(), ["en", ...locales].sort());
  for (const [language, text] of Object.entries(all)) {
    assert.deepEqual(Object.keys(text), Object.keys(all.en), language);
    for (const value of Object.values(text)) assert.ok(value.trim(), language);
  }
  const arabic = load("#Zg", { languages: ["xx", "ar-EG", "en"] });
  assert.deepEqual([arabic.root.lang, arabic.root.dir, arabic.status.textContent], ["ar", "rtl", all.ar.open]);
  assert.equal(load("#Zg", { languages: ["constructor"] }).root.lang, "en");
});

test("the device decides between the themes until the person does", () => {
  for (const dark of [true, false]) {
    const page = load("#Zg", { dark });
    assert.equal(page.root.dataset.theme, dark ? "dark" : "light");
    page.theme.fire("click");
    assert.equal(page.root.dataset.theme, dark ? "light" : "dark");
  }
});

test("only a click dispatches the original fragment and preserves the current address", () => {
  for (const token of ["Zg", "Zm8", "-_8A", Buffer.alloc(4096, 255).toString("base64url")]) {
    const page = load(`#${token}`);
    assert.equal(page.open.hidden, false);
    assert.equal(page.broken.hidden, true);
    assert.deepEqual(page.attempts, []);
    assert.deepEqual(page.blobs, []);
    page.open.fire("click");
    assert.deepEqual(page.attempts, [`tunvi://open/#${token}`]);
    assert.equal(page.href, `${pageURL}#${token}`);
    assert.ok(!page.status.textContent.includes(token));
  }
});

test("missing, noncanonical and oversized fragments never dispatch", () => {
  const { en } = translations();
  for (const suffix of ["", "#", "?invitation=Zg", "#Z", "#Zh", "#Zm9", "#Zg==",
    "#++8A", "#//8A", "#Zg%20", "#Zg#x", `#${"A".repeat(5463)}`]) {
    const page = load(suffix);
    assert.equal(page.open.hidden, true);
    assert.equal(page.broken.hidden, false);
    page.open.fire("click");
    page.save.fire("click");
    page.pass();
    assert.deepEqual(page.attempts, []);
    assert.deepEqual(page.blobs, []);
    assert.equal(page.help.hidden, true);
    assert.equal(page.status.textContent, new URL(pageURL + suffix).hash ? en.invalid : en.missing);
  }
});

test("a replacement invitation supersedes the previous one", () => {
  const page = load("#Zg");
  page.changeHash("Zm8");
  page.open.fire("click");
  assert.deepEqual(page.attempts, ["tunvi://open/#Zm8"]);
  page.changeHash("bad!");
  page.pass();
  page.open.fire("click");
  assert.deepEqual(page.attempts, ["tunvi://open/#Zm8"]);
  assert.equal(page.help.hidden, true);
});

test("help appears only if the app did not open", () => {
  for (const blockOpen of [false, true]) {
    const page = load("#Zg", { blockOpen });
    assert.equal(page.help.hidden, true);
    assert.doesNotThrow(() => page.open.fire("click"));
    assert.equal(page.help.hidden, true);
    page.pass();
    assert.equal(page.help.hidden, false);
    assert.equal(page.open.hidden, false);
    assert.equal(page.href, pageURL + "#Zg");
  }
  const opened = load("#Zg");
  opened.open.fire("click");
  opened.hide();
  opened.pass();
  assert.equal(opened.help.hidden, true);

  const confirmedLate = load("#Zg");
  confirmedLate.open.fire("click");
  confirmedLate.pass();
  confirmedLate.hide();
  assert.equal(confirmedLate.help.hidden, true);

  const saved = load("#Zg");
  saved.open.fire("click");
  saved.pass();
  saved.save.fire("click");
  saved.hide(); // a save dialog, for example
  assert.equal(saved.help.hidden, false);
});

test("each device gets a download that it can install", () => {
  const latest = "https://github.com/honorens/tunvi/releases/latest";
  const mac = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Safari";
  for (const [agent, touch, href] of [
    [android, 5, `${latest}/download/Tunvi-android.apk`],
    ["Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130", 10, `${latest}/download/Tunvi-windows-amd64.exe`],
    [mac, 0, `${latest}/download/Tunvi-macos.zip`],
    [mac, 5, "https://apps.apple.com/app/happ-proxy-utility/id6504287215"],
    [iphone, 5, "https://apps.apple.com/app/happ-proxy-utility/id6504287215"],
    ["Mozilla/5.0 (X11; Linux x86_64) Firefox/140", 0, latest],
  ]) {
    assert.equal(load("#Zg", { agent, touch }).get.href, href);
  }
});

test("saving creates a text Blob; the detached link contains only its opaque URL", async () => {
  const page = load("#Zg");
  page.changeHash("Zm8");
  page.save.fire("click");
  assert.equal(page.blobs.length, 1);
  assert.equal(page.blobs[0].type, "text/plain;charset=utf-8");
  assert.equal(await page.blobs[0].text(), "tunvi://open/#Zm8\n");
  assert.deepEqual(page.downloads, [{ href: "blob:opaque-1", filename: "Tunvi-invite.txt" }]);
  assert.equal(page.hint.textContent, translations().en.saved);
  assert.deepEqual(page.attempts, []);
  assert.deepEqual(page.revoked, []);
  page.pass();
  assert.deepEqual(page.revoked, ["blob:opaque-1"]);

  const blocked = load("#Zg", { blockDownload: true });
  assert.doesNotThrow(() => blocked.save.fire("click"));
  assert.equal(blocked.hint.textContent, translations().en.blocked);
});

test("an iPhone copies the raw link for another VPN app", async () => {
  const link = "vless://id@vpn.example.com:443?a=b~~~???#name";
  const page = load("#" + Buffer.from(link).toString("base64url"), { agent: iphone });
  page.save.fire("click");
  await new Promise(setImmediate);
  assert.deepEqual(page.copies, [link]);
  assert.deepEqual(page.blobs, []);
  assert.equal(page.save.label.textContent, translations().en.copied);
});
