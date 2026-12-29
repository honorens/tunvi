(() => {
  "use strict";

  // Old phones keep old browsers: use nothing newer than ECMAScript 2017.

  // Unpadded base64url of at most profile.MaxLinkBytes (4096 bytes).
  const maxEncodedLength = 5462;
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
  // How long the system may take to bring the app to the front.
  const openingTime = 2200;
  const releases = "https://github.com/honorens/tunvi/releases/latest";
  const rightToLeft = ["ar", "fa", "ur"];

  const find = (id) => document.getElementById(id);
  const root = document.documentElement;
  const button = find("open"), broken = find("broken"), status = find("status"), help = find("help");
  const get = find("get"), save = find("save"), hint = find("hint"), theme = find("theme");

  // --- language and device

  const language = (navigator.languages || [navigator.language || "en"])
    .map((tag) => tag.toLowerCase().split("-")[0].replace(/^in$/, "id"))
    .find((code) => Object.keys(translations).includes(code)) || "en";
  const text = translations[language];
  root.lang = language;
  root.dir = rightToLeft.includes(language) ? "rtl" : "ltr";

  const agent = navigator.userAgent;
  // An iPad introduces itself as a Mac, but no Mac has a touch screen.
  const apple = /iPhone|iPad|iPod/.test(agent) || /Macintosh/.test(agent) && navigator.maxTouchPoints > 1;
  // There is no Tunvi in the App Store. Happ accepts the same connection.
  const download = apple ? "https://apps.apple.com/app/happ-proxy-utility/id6504287215"
    : /Android/.test(agent) ? releases + "/download/Tunvi-android.apk"
    : /Windows/.test(agent) ? releases + "/download/Tunvi-windows-amd64.exe"
    : /Macintosh/.test(agent) ? releases + "/download/Tunvi-macos.zip"
    : releases;

  // --- appearance

  const dark = matchMedia("(prefers-color-scheme: dark)");
  let chosen = ""; // the device decides
  const setTunnel = window.startTunnel ? window.startTunnel(find("tunnel"), find("dial")) : null;
  if (!setTunnel) find("tunnel").hidden = true;

  function paint() {
    const light = (chosen || (dark.matches ? "dark" : "light")) === "light";
    const alarm = button.hidden, busy = root.classList.contains("opening");
    root.dataset.theme = light ? "light" : "dark";
    document.querySelector('meta[name="theme-color"]').content = light ? "#e3eaf1" : "#080e17";
    if (setTunnel) setTunnel({
      light,
      speed: busy ? 3.8 : alarm ? 0.12 : 0.52,
      tint: alarm ? (light ? [0.682, 0.192, 0.137] : [1, 0.502, 0.427])
        : light ? [1, 0.718, 0.341] : [1, 0.737, 0.384],
    });
  }

  function state(name) {
    for (const other of ["ready", "opening", "asking"]) root.classList.toggle(other, other === name);
    help.hidden = name !== "asking";
    paint();
  }

  // --- invitation

  function canonical(token) {
    if (!token || token.length > maxEncodedLength || /[^A-Za-z0-9_-]/.test(token)) {
      return false;
    }

    // Check the unused bits in the last character without decoding the link.
    const last = alphabet.indexOf(token[token.length - 1]);
    switch (token.length % 4) {
      case 0: return true;
      case 2: return (last & 15) === 0;
      case 3: return (last & 3) === 0;
      default: return false;
    }
  }

  function token() {
    // Keep the original fragment in the address: embedded browsers use it
    // when handing the current page off to the user's external browser.
    const value = location.hash.slice(1);
    return canonical(value) ? value : "";
  }

  let waiting, launched = false;

  function updateInvitation() {
    clearTimeout(waiting);
    launched = false;
    const valid = Boolean(token());
    button.hidden = !valid;
    broken.hidden = valid;
    status.textContent = valid ? text.open : location.hash ? text.invalid : text.missing;
    state(valid ? "ready" : "");
  }

  function askForHelp() {
    status.textContent = text.open;
    hint.textContent = apple ? text.happHint : text.hint;
    state("asking");
  }

  button.addEventListener("click", () => {
    const value = token();
    if (!value) return;
    launched = true;
    status.textContent = text.opening;
    state("opening");
    clearTimeout(waiting);
    waiting = setTimeout(askForHelp, openingTime);
    // Dispatch synchronously so the browser can use this click's activation.
    try {
      location.assign("tunvi://open/#" + value);
    } catch (error) {
      // Embedded browsers may block app links. The help appears anyway.
    }
  });

  document.addEventListener("visibilitychange", () => {
    // The app came to the front, perhaps after a question of the browser.
    // Nobody needs help when they return.
    if (document.visibilityState === "hidden" && launched) updateInvitation();
  });

  function saveFile(value) {
    let blobURL;
    try {
      blobURL = URL.createObjectURL(new Blob(["tunvi://open/#" + value + "\n"], { type: "text/plain;charset=utf-8" }));
      // The detached link contains only an opaque Blob URL, never the invitation itself.
      const file = document.createElement("a");
      file.href = blobURL;
      file.download = "Tunvi-invite.txt";
      file.click();
      hint.textContent = text.saved;
    } catch (error) {
      hint.textContent = text.blocked;
    } finally {
      // Give the browser time to start reading the file before revoking its URL.
      if (blobURL) setTimeout(() => URL.revokeObjectURL(blobURL), 30000);
    }
  }

  // Other VPN apps accept the raw link inside the invitation. It is ASCII.
  async function copyLink(value) {
    try {
      await navigator.clipboard.writeText(atob(value.replace(/-/g, "+").replace(/_/g, "/")));
      save.querySelector("span").textContent = text.copied;
      setTimeout(() => { save.querySelector("span").textContent = text.copy; }, 2000);
    } catch (error) {
      hint.textContent = text.blocked;
    }
  }

  save.addEventListener("click", () => {
    const value = token();
    launched = false;
    if (value) (apple ? copyLink : saveFile)(value);
  });

  theme.addEventListener("click", () => {
    chosen = root.dataset.theme === "light" ? "dark" : "light";
    paint();
  });

  find("question").textContent = text.question;
  get.href = download;
  get.querySelector("span").textContent = apple ? text.getHapp : text.get;
  save.querySelector("span").textContent = apple ? text.copy : text.save;
  theme.setAttribute("aria-label", text.theme);
  button.setAttribute("aria-label", text.open);
  dark.addListener(paint); // addEventListener is missing in old Safari
  window.addEventListener("hashchange", updateInvitation);
  updateInvitation();
})();
