"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const html = fs.readFileSync(path.join(__dirname, "index.html"), "utf8");
const script = new vm.Script(fs.readFileSync(path.join(__dirname, "open.js"), "utf8"));
const pageURL = "https://honorens.github.io/tunvi/open/";

function load(suffix, { blockOpen, blockDownload, noBlobURL } = {}) {
  let url = new URL(pageURL + suffix);
  let hashchange;
  const clicks = {};
  const attempts = [];
  const blobs = [];
  const downloads = [];
  const cleanup = [];
  const revoked = [];
  const historyWrites = [];
  const control = (id) => ({
    hidden: true,
    addEventListener(name, listener) {
      assert.equal(name, "click");
      clicks[id] = listener;
    },
  });
  const button = control("open");
  const download = control("download");
  const fileFallback = { hidden: true };
  const status = { textContent: "" };
  script.runInNewContext({
    document: {
      getElementById: (id) => ({ open: button, download, "file-fallback": fileFallback, status })[id],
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
    Blob,
    URL: noBlobURL ? {} : {
      createObjectURL(blob) {
        blobs.push(blob);
        return `blob:opaque-${blobs.length}`;
      },
      revokeObjectURL(target) {
        revoked.push(target);
      },
    },
    setTimeout: (callback) => cleanup.push(callback),
    window: {
      addEventListener(name, listener) {
        assert.equal(name, "hashchange");
        hashchange = listener;
      },
    },
    location: {
      get href() { return url.href; },
      get hash() { return url.hash; },
      assign(target) {
        attempts.push(target);
        if (blockOpen) throw new Error("App links disabled");
      },
    },
    history: {
      replaceState(state, title, target) {
        historyWrites.push({ state, title, target });
        url = new URL(target);
      },
    },
  });
  return {
    get href() { return url.href; },
    changeHash(hash) {
      url.hash = hash;
      hashchange();
    },
    click: clicks.open,
    download: clicks.download,
    attempts,
    blobs,
    downloads,
    cleanup,
    revoked,
    historyWrites,
    button,
    fileFallback,
    status,
  };
}

test("static page is referrer-free, with only local assets and a fixed download link", () => {
  assert.ok(html.includes(`Content-Security-Policy" content="default-src 'none'; script-src 'self'; style-src 'self'; base-uri 'none'; form-action 'none'"`));
  assert.match(html, /name="referrer" content="no-referrer"/);
  assert.match(html, /<button id="open" type="button" hidden>Open in Tunvi<\/button>/);
  assert.match(html, /<li id="file-fallback" hidden>/);
  assert.match(html, />Download invitation \(\.txt\)<\/button>/);
  assert.deepEqual([...html.matchAll(/\b(?:src|href)="([^"]+)"/g)].map((match) => match[1]), [
    "./open.css",
    "./open.js",
    "https://github.com/honorens/tunvi/releases/latest",
  ]);
  assert.match(html, /rel="noopener noreferrer"/);
});

test("only a click dispatches the original fragment and preserves the current address", () => {
  for (const token of ["Zg", "Zm8", "-_8A", Buffer.alloc(4096, 255).toString("base64url")]) {
    const page = load(`#${token}`);
    assert.equal(page.href, `${pageURL}#${token}`);
    assert.equal(page.button.hidden, false);
    assert.deepEqual(page.attempts, []);
    assert.deepEqual(page.blobs, []);
    page.click();
    assert.deepEqual(page.attempts, [`tunvi://open/#${token}`]);
    assert.equal(page.href, `${pageURL}#${token}`);
    assert.deepEqual(page.historyWrites, []);
    assert.ok(!page.status.textContent.includes(token));
  }
});

test("missing, noncanonical and oversized fragments never dispatch", () => {
  for (const suffix of ["", "#", "?invitation=Zg", "#Z", "#Zh", "#Zm9", "#Zg==",
    "#++8A", "#//8A", "#Zg%20", "#Zg#x", `#${"A".repeat(5463)}`]) {
    const page = load(suffix);
    assert.equal(page.button.hidden, true);
    assert.equal(page.fileFallback.hidden, true);
    page.click();
    page.download();
    assert.deepEqual(page.attempts, []);
    assert.deepEqual(page.blobs, []);
    assert.deepEqual(page.historyWrites, []);
    assert.match(page.status.textContent, /^No invitation found|^This invitation link is invalid/);
  }
});

test("a replacement invitation supersedes the previous one and survives reload", () => {
  const page = load("#Zg");
  page.changeHash("Zm8");
  page.click();
  assert.deepEqual(page.attempts, ["tunvi://open/#Zm8"]);
  const reloaded = load(page.href.slice(pageURL.length));
  reloaded.click();
  assert.deepEqual(reloaded.attempts, ["tunvi://open/#Zm8"]);
  page.changeHash("bad!");
  page.click();
  assert.deepEqual(page.attempts, ["tunvi://open/#Zm8"]);
});

test("a blocked app link leaves the complete address for Open in browser", () => {
  const page = load("#Zg", { blockOpen: true });
  assert.equal(page.href, pageURL + "#Zg");
  assert.doesNotThrow(page.click);
  assert.deepEqual(page.attempts, ["tunvi://open/#Zg"]);
  assert.equal(page.href, pageURL + "#Zg");
  assert.match(page.status.textContent, /^If Tunvi doesn’t open/);
});

test("only the download click creates a text Blob; the detached link contains only its opaque URL", async () => {
  const page = load("#Zg");
  assert.equal(page.fileFallback.hidden, false);
  assert.deepEqual(page.blobs, []);
  page.changeHash("Zm8");
  page.download();
  assert.equal(page.blobs.length, 1);
  assert.equal(page.blobs[0].type, "text/plain;charset=utf-8");
  assert.equal(await page.blobs[0].text(), "tunvi://open/#Zm8\n");
  assert.deepEqual(page.downloads, [{ href: "blob:opaque-1", filename: "tunvi-invitation.txt" }]);
  assert.equal(page.href, pageURL + "#Zm8");
  assert.deepEqual(page.attempts, []);
  assert.deepEqual(page.revoked, []);
  assert.equal(page.cleanup.length, 1);
  page.cleanup[0]();
  assert.deepEqual(page.revoked, ["blob:opaque-1"]);
});

test("unavailable or blocked text downloads leave the other options available", () => {
  const unsupported = load("#Zg", { noBlobURL: true });
  assert.equal(unsupported.fileFallback.hidden, true);
  assert.equal(unsupported.button.hidden, false);

  const blocked = load("#Zg", { blockDownload: true });
  assert.doesNotThrow(blocked.download);
  assert.match(blocked.status.textContent, /couldn’t download/);
  assert.equal(blocked.href, pageURL + "#Zg");
  assert.equal(blocked.cleanup.length, 1);
});
