(() => {
  "use strict";

  // Unpadded base64url of at most profile.MaxLinkBytes (4096 bytes).
  const maxEncodedLength = 5462;
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
  const button = document.getElementById("open");
  const download = document.getElementById("download");
  const fileFallback = document.getElementById("file-fallback");
  const status = document.getElementById("status");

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

  function appURL() {
    // Keep the original fragment in the address: embedded browsers use it
    // when handing the current page off to the user's external browser.
    const token = location.hash.slice(1);
    return canonical(token) ? "tunvi://open/#" + token : "";
  }

  function updateInvitation() {
    const valid = Boolean(appURL());
    button.hidden = !valid;
    fileFallback.hidden = !valid || typeof URL.createObjectURL !== "function";
    status.textContent = valid
      ? "Open the invitation in Tunvi to review the server."
      : location.hash
        ? "This invitation link is invalid. Ask the sender for a new link or QR code."
        : "No invitation found. Open the original link from the sender.";
  }

  button.addEventListener("click", () => {
    const invitation = appURL();
    if (!invitation) return;
    status.textContent = "If Tunvi doesn’t open, try the options below.";
    // Dispatch synchronously so the browser can use this click's activation.
    try {
      location.assign(invitation);
    } catch {
      // Embedded browsers may block app links. The help below remains available.
    }
  });

  download.addEventListener("click", () => {
    const invitation = appURL();
    if (!invitation) return;
    let blobURL;
    try {
      blobURL = URL.createObjectURL(new Blob([invitation + "\n"], { type: "text/plain;charset=utf-8" }));
      // The detached link contains only an opaque Blob URL, never the invitation itself.
      const file = document.createElement("a");
      file.href = blobURL;
      file.download = "tunvi-invitation.txt";
      file.click();
      status.textContent = "If the file didn’t download, try Open in browser or ask the sender for a QR code.";
    } catch {
      status.textContent = "This browser couldn’t download the invitation. Try the other options below.";
    } finally {
      // Give the browser time to start reading the file before revoking its URL.
      if (blobURL) setTimeout(() => URL.revokeObjectURL(blobURL), 30_000);
    }
  });

  window.addEventListener("hashchange", updateInvitation);
  updateInvitation();
})();
