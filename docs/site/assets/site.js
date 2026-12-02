// 1loop's release page: the hero's entrance, the replayed session, Loopy and
// what it is doing, the approval modes, and the downloads of the newest
// release of each channel, read from GitHub. Animations use GSAP
// (assets/vendor); without it, or with reduced motion, everything shows still.
// Without JavaScript (or GitHub), the page keeps the stable files it was
// built with.
(() => {
  "use strict";
  const gsap = window.gsap;
  const motion = !!gsap && !matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!motion) document.documentElement.classList.remove("js"); // the hero shows at once
  const $ = (selector, scope = document) => scope.querySelector(selector);
  const $$ = (selector, scope = document) => [...scope.querySelectorAll(selector)];
  const random = (min, max) => min + Math.random() * (max - min);
  // Runs on(true) while el is on screen, on(false) when it leaves.
  const whileSeen = (el, on, threshold = 0.3) => new IntersectionObserver(([entry]) => on(entry.isIntersecting), { threshold }).observe(el);

  // ------------------------------------------------------------ Loopy
  // A face as in the app (internal/ui/loopy_face.go): its ring, its two eyes.
  const face = (svg) => ({ svg, body: $(".body", svg), eyes: $(".eyes", svg), eye: $$(".eye", svg) });
  const blink = (f) => gsap.to(f.eye, { scaleY: 0.1, transformOrigin: "50% 50%", duration: 0.07, yoyo: true, repeat: 1, ease: "power1.in" });
  // Blinks now and then, until the returned function is called.
  const blinking = (f) => {
    let call;
    const next = () => { call = gsap.delayedCall(random(2.2, 5), () => { blink(f); if (Math.random() < 0.2) gsap.delayedCall(0.22, () => blink(f)); next(); }); };
    next();
    return () => call && call.kill();
  };
  // The eyes follow the pointer, within the ring.
  const follow = (f, reach) => {
    const x = gsap.quickTo(f.eyes, "x", { duration: 0.5, ease: "power3.out" });
    const y = gsap.quickTo(f.eyes, "y", { duration: 0.5, ease: "power3.out" });
    let on = true;
    addEventListener("pointermove", (event) => {
      if (!on) return;
      const box = f.svg.getBoundingClientRect();
      const dx = event.clientX - (box.left + box.width / 2);
      const dy = event.clientY - (box.top + box.height / 2);
      const length = Math.hypot(dx, dy) || 1;
      const pull = Math.min(1, length / 400);
      x((dx / length) * reach * pull);
      y((dy / length) * reach * pull);
    }, { passive: true });
    return (value) => { on = value; };
  };

  // ------------------------------------------------------------- hero
  // It comes in once, on load; nothing else moves because the page scrolls.
  if (motion) {
    gsap.set([".hero-text > *", ".stage"], { opacity: 1, animation: "none" });
    const intro = gsap.timeline({ defaults: { ease: "power3.out", duration: 0.9 } });
    intro
      .from(".hero-text > *", { y: 18, autoAlpha: 0, stagger: 0.08 })
      .from(".stage", { y: 40, autoAlpha: 0, duration: 1.1 }, "<0.25");

    // Loopy climbs onto the window, hops now and then, and watches you.
    const peek = face($(".peek"));
    intro.from(peek.svg, { y: 40, scaleY: 0.6, autoAlpha: 0, transformOrigin: "50% 100%", duration: 0.8, ease: "back.out(2.2)" }, "-=0.4");
    blinking(peek);
    follow(peek, 5);
    const hop = () => gsap.timeline()
      .to(peek.svg, { scaleY: 0.86, scaleX: 1.1, transformOrigin: "50% 100%", duration: 0.14, ease: "power2.in" })
      .to(peek.svg, { y: -16, scaleY: 1.08, scaleX: 0.94, duration: 0.28, ease: "power2.out" })
      .to(peek.svg, { y: 0, scaleY: 1, scaleX: 1, duration: 0.5, ease: "bounce.out" });
    peek.svg.style.pointerEvents = "auto";
    peek.svg.addEventListener("pointerenter", hop);
    const hops = () => gsap.delayedCall(random(6, 10), () => { hop(); hops(); });
    intro.call(hops);
  }

  // ------------------------------------------------- the replayed session
  // What the activity line under the chat says at each step, with the work
  // ring's glyph, as in the app.
  const session = $("#session");
  const steps = $$("[data-step]", session);
  const ring = $("#ring");
  const label = $("#activity");
  const glyph = (name) => {
    $$(".glyph", ring).forEach((g) => g.setAttribute("opacity", g.dataset.glyph === name ? "1" : "0"));
    const done = name === "done";
    ring.classList.toggle("done", done);
    $(".arc", ring).setAttribute("opacity", done ? "0" : "1");
    $(".full", ring).setAttribute("opacity", done ? "1" : "0");
  };
  const script = [
    // [seconds before, step shown (or -1), glyph, label, counting seconds]
    [0.6, 0, "think", "Thinking…"],
    [1.5, -1, "read", "Reading internal/cache/lru.go…"],
    [0.9, 1, "bash", "Running go test -race -count=20…", true],
    [2.6, 2, "write", "Writing…"],
    [1.3, 3, "edit", "Editing internal/cache/lru.go…"],
    [1.1, 4, "bash", "Running go test -race -count=50…", true],
    [2.2, 5, "write", "Writing…"],
    [1.2, 6, "done", "Done"],
  ];
  if (motion) {
    const replay = gsap.timeline({ paused: true, repeat: -1, repeatDelay: 4.5 });
    replay.set(steps, { display: "none" }).call(() => { glyph("think"); label.textContent = "Thinking…"; });
    let at = 0;
    script.forEach(([wait, step, name, text, counting], i) => {
      at += wait;
      replay.call(() => { glyph(name); label.textContent = text; }, null, at);
      if (step >= 0) replay.set(steps[step], { display: "" }, at).fromTo(steps[step], { autoAlpha: 0, y: 14 }, { autoAlpha: 1, y: 0, duration: 0.5, ease: "power3.out" }, at);
      if (counting) { // the seconds of the command running
        const clock = { s: 0 };
        const span = script[i + 1][0];
        replay.fromTo(clock, { s: 0 }, { s: span, duration: span, ease: "none", onUpdate: () => { const s = Math.floor(clock.s); if (s) label.textContent = `${text} ${s} s`; } }, at);
      }
    });
    replay.to({}, { duration: 0.01 }, at + 0.01);
    whileSeen(session, (seen) => (seen ? replay.play() : replay.pause()), 0.2);
  } else {
    glyph("done");
    label.textContent = "Done";
  }

  // ------------------------------------------- what Loopy is doing
  const big = face($("#loopy-face"));
  const moodLine = $("#mood");
  const zzz = $$(".zzz span");
  const moods = {
    idle: ["Waiting for you", "#7fc88f"],
    reading: ["Reading 14 new emails", "#ffb000"],
    thinking: ["Planning your week", "#ffb000"],
    happy: ["3 replies drafted, waiting for you", "#7fc88f"],
    sleep: ["Asleep until your morning routine", "#6c6c6c"],
  };
  let mood = null;
  let stopMood = () => {};
  const bigFollow = motion ? follow(big, 7) : () => {};
  const d = (seconds) => (motion ? seconds : 0);
  const neutral = () => {
    gsap.killTweensOf([big.body, big.eyes, ...big.eye, ...zzz]);
    gsap.to(big.body, { x: 0, y: 0, scale: 1, scaleX: 1, scaleY: 1, rotation: 0, svgOrigin: "60 100", duration: d(0.4) });
    gsap.to(big.eyes, { x: 0, y: 0, duration: d(0.4) });
    gsap.to(big.eye, { scaleY: 1, scaleX: 1, transformOrigin: "50% 50%", duration: d(0.25) });
    gsap.set(zzz, { autoAlpha: 0 });
  };
  const setMood = (name) => {
    if (name === mood) return;
    mood = name;
    stopMood();
    neutral();
    const [text, color] = moods[name];
    moodLine.textContent = text;
    moodLine.style.setProperty("--mood", color);
    bigFollow(name === "idle");
    $$("[data-mood]").forEach((b) => b.setAttribute("aria-selected", String(b.dataset.mood === name)));
    const tl = gsap.timeline({ delay: d(0.35), repeat: motion ? -1 : 0 });
    let stopBlink = () => {};
    switch (name) {
      case "idle":
        if (motion) {
          stopBlink = blinking(big);
          tl.to(big.body, { y: -4, duration: 1.6, ease: "sine.inOut", yoyo: true, repeat: 1 });
        }
        break;
      case "reading": // eyes run along the lines, half closed
        tl.set(big.eye, { scaleY: 0.72, transformOrigin: "50% 50%", overwrite: "auto" })
          .fromTo(big.eyes, { x: -7, y: 2 }, { x: 7, duration: d(0.9), ease: "none" })
          .to(big.eyes, { x: -7, y: 6, duration: d(0.22), ease: "power2.inOut" })
          .to(big.eyes, { x: 7, duration: d(0.9), ease: "none" })
          .to(big.eyes, { x: -7, y: 2, duration: d(0.22), ease: "power2.inOut" });
        break;
      case "thinking": // eyes up and wandering, the head tilting from side to side
        gsap.to(big.eyes, { x: -5, y: -6, duration: d(0.5), ease: "power3.out", overwrite: "auto" });
        if (motion) {
          tl.to(big.body, { rotation: -7, svgOrigin: "60 100", duration: 1.1, ease: "sine.inOut" })
            .to(big.eyes, { x: 5, y: -7, duration: 0.5, ease: "power2.inOut" }, "<0.4")
            .to(big.body, { rotation: 6, svgOrigin: "60 100", duration: 1.2, ease: "sine.inOut" })
            .to(big.eyes, { x: -5, y: -6, duration: 0.5, ease: "power2.inOut" }, "<0.5");
          stopBlink = blinking(big);
        }
        break;
      case "happy": // squinting with joy, two hops
        gsap.to(big.eye, { scaleY: 0.35, scaleX: 1.15, transformOrigin: "50% 50%", duration: d(0.2), overwrite: "auto" });
        if (motion) {
          tl.repeatDelay(1.1);
          for (let i = 0; i < 2; i++) {
            tl.to(big.body, { scaleY: 0.88, scaleX: 1.1, svgOrigin: "60 100", duration: 0.12, ease: "power2.in" })
              .to(big.body, { y: -18, scaleY: 1.06, scaleX: 0.95, duration: 0.26, ease: "power2.out" })
              .to(big.body, { y: 0, scaleY: 1, scaleX: 1, duration: 0.36, ease: "bounce.out" });
          }
        }
        break;
      case "sleep": // eyes shut, breathing, z z Z
        gsap.to(big.eye, { scaleY: 0.08, transformOrigin: "50% 50%", duration: d(0.4), ease: "power2.inOut", overwrite: "auto" });
        gsap.to(big.eyes, { y: 4, duration: d(0.6), overwrite: "auto" });
        if (motion) {
          tl.to(big.body, { scale: 1.035, svgOrigin: "60 100", duration: 1.8, ease: "sine.inOut", yoyo: true, repeat: 1 }, 0);
          zzz.forEach((z, i) => {
            tl.fromTo(z, { x: 0, y: 0, autoAlpha: 0, scale: 0.6 }, { x: 18 + i * 10, y: -40 - i * 12, autoAlpha: 1, scale: 1 + i * 0.2, duration: 1.4, ease: "sine.out" }, i * 0.9)
              .to(z, { autoAlpha: 0, duration: 0.5 }, i * 0.9 + 1.1);
          });
        } else {
          zzz.forEach((z, i) => gsap.set(z, { x: 18 + i * 10, y: -40 - i * 12, autoAlpha: 1 }));
        }
        break;
    }
    stopMood = () => { tl.kill(); stopBlink(); };
  };
  if (gsap) {
    // Loopy goes through its day while you watch, until you pick a moment.
    const order = Object.keys(moods);
    let chosen = false;
    let cycle = null;
    const tour = () => { cycle = gsap.delayedCall(4.2, () => { setMood(order[(order.indexOf(mood) + 1) % order.length]); tour(); }); };
    $$("[data-mood]").forEach((button) => button.addEventListener("click", () => { chosen = true; if (cycle) cycle.kill(); setMood(button.dataset.mood); }));
    setMood("idle");
    if (motion) {
      whileSeen(big.svg, (seen) => { if (cycle) cycle.kill(); if (seen && !chosen) tour(); });
      big.svg.addEventListener("click", () => { if (mood === "sleep") { chosen = true; if (cycle) cycle.kill(); setMood("idle"); } else { blink(big); } });
    }
  } else {
    $(".tabs[aria-label='What Loopy is doing']").hidden = true;
  }

  // -------------------------------------------------- approval modes
  const modes = {
    approval: {
      text: "Every command and every edit waits for your yes. You see the command, or the edit with its diff, and you can change an edit before it is written.",
      state: null,
    },
    auto: {
      text: "What cannot do harm runs at once: edits in the project, read-only commands. Anything else goes to a reviewer model first, which lets it through or hands it to you with its reason. With a ChatGPT account, or Claude Code's own Auto mode.",
      state: "<b>Reviewer:</b> it rewrites a remote branch. Asking you.",
    },
    yolo: {
      text: "The agent runs commands and edits on its own, in its project. For a sandbox, a VM, or a task you watch. You can still stop it at any step.",
      state: "<b>Ran</b> without asking.",
    },
  };
  const tabs = $$("[data-mode]");
  const modeCard = $("#mode-card");
  const modeText = $("#mode-text");
  const modeState = $("#mode-state");
  const modeButtons = $("#mode-buttons");
  const select = (list, button) => list.forEach((b) => b.setAttribute("aria-selected", String(b === button)));
  tabs.forEach((tab) => tab.addEventListener("click", () => {
    select(tabs, tab);
    const mode = modes[tab.dataset.mode];
    modeText.textContent = mode.text;
    modeButtons.hidden = tab.dataset.mode === "yolo";
    modeState.hidden = !mode.state;
    modeState.innerHTML = mode.state || "";
    if (motion) gsap.fromTo(modeCard, { y: 6, autoAlpha: 0.4 }, { y: 0, autoAlpha: 1, duration: 0.35, ease: "power2.out" });
  }));

  // ------------------------------------------------------- downloads
  const os = (() => {
    const ua = navigator.userAgent;
    if (/Android/i.test(ua)) return "android";
    if (/Windows/i.test(ua)) return "windows";
    if (/Linux|X11/i.test(ua)) return "linux";
    return "";
  })();
  // What each platform offers, the first file found being the main one.
  const kinds = {
    linux: [[/^1loop-\d[^/]*-linux-amd64\.tar\.gz$/, "Archive", ".tar.gz"], [/^1loop-\d[^/]*-amd64\.deb$/, "Debian, Ubuntu", ".deb"], [/^1loop-\d[^/]*\.AppImage$/, "AppImage", ".AppImage"], [/^1loop-\d[^/]*\.flatpak$/, "Flatpak", ".flatpak"]],
    windows: [[/^1loop-\d[^/]*-windows-amd64-setup\.exe$/, "Installer", "setup .exe"], [/^1loop-\d[^/]*-windows-amd64\.exe$/, "Portable", ".exe"], [/^1loop-\d[^/]*-windows-amd64\.zip$/, "Archive", ".zip"]],
    android: [[/^1loop-[^-]+(?:-[a-z]+\.\d+)?\.apk$/, "APK", ".apk"], [/-debug\.apk$/, "APK", "debug .apk"]],
    server: [[/^1loop-server-.*-linux-amd64$/, "Linux", "binary"], [/^1loop-server-.*-windows-amd64\.exe$/, "Windows", ".exe"]],
  };
  const names = { linux: "Linux", windows: "Windows", android: "Android" };
  const size = (bytes) => (bytes > 1e6 ? (bytes / 1e6).toFixed(bytes > 1e8 ? 0 : 1) + " MB" : Math.round(bytes / 1e3) + " kB");
  // From the tag: a beta published without the prerelease flag stays a beta.
  const channelOf = (release) => (/-beta/.test(release.tag_name) ? "beta" : /-alpha/.test(release.tag_name) ? "alpha" : /^v\d+\.\d+\.\d+$/.test(release.tag_name) ? "stable" : "");
  const releaseLine = $("#release");
  const heroLabel = $("#hero-label");
  const hero = $("#hero-download");
  const latest = {};

  const show = (channel) => {
    const release = latest[channel];
    if (!release) return;
    const version = release.tag_name.replace(/^v/, "");
    const date = new Date(release.published_at).toISOString().slice(0, 10);
    releaseLine.innerHTML = `Version <b></b> · ${date} · <a href="${release.html_url}">Release notes</a>`;
    $("b", releaseLine).textContent = version;
    for (const [platform, list] of Object.entries(kinds)) {
      const box = $(`[data-files="${platform}"]`);
      const found = [];
      for (const [pattern, title, kind] of list) {
        const asset = release.assets.find((a) => pattern.test(a.name) && !found.some((f) => f.asset === a));
        if (asset && !(platform === "android" && found.length)) found.push({ asset, title, kind });
      }
      if (!found.length) { // never the files of the channel shown before
        const none = document.createElement("span");
        none.className = "none";
        none.textContent = "Not in this release";
        box.replaceChildren(none);
        if (platform === os) { // nor the hero's download
          hero.href = "#download";
          heroLabel.textContent = "Download 1loop";
        }
        continue;
      }
      box.replaceChildren(...found.map(({ asset, title, kind }, i) => {
        const a = document.createElement("a");
        a.className = "file" + (i === 0 && platform !== "server" ? " main" : "");
        a.href = asset.browser_download_url;
        a.innerHTML = "<b></b><span></span>";
        $("b", a).textContent = title;
        $("span", a).textContent = `${kind} · ${size(asset.size)}`;
        return a;
      }));
      if (platform === os) {
        hero.href = $(".file", box).href;
        heroLabel.textContent = `Download for ${names[os]}`;
      }
    }
  };

  const channels = $$("[data-channel]");
  channels.forEach((tab) => tab.addEventListener("click", () => { select(channels, tab); show(tab.dataset.channel); }));

  if (os) {
    const row = $(`.platform[data-os="${os}"]`);
    $("h3", row).insertAdjacentHTML("beforeend", '<span class="yours">This device</span>');
    heroLabel.textContent = `Download for ${names[os]}`;
  }

  fetch("https://api.github.com/repos/Feur-Inc/1loop/releases?per_page=30", { headers: { Accept: "application/vnd.github+json" } })
    .then((r) => (r.ok ? r.json() : Promise.reject(r.status)))
    .then((releases) => {
      for (const release of releases) {
        const channel = channelOf(release);
        if (channel && !release.draft && !latest[channel]) latest[channel] = release;
      }
      // Beta by default; the stable release where there is no beta yet.
      const pick = latest.beta ? "beta" : "stable";
      channels.forEach((tab) => {
        tab.hidden = !latest[tab.dataset.channel];
        tab.setAttribute("aria-selected", String(tab.dataset.channel === pick));
      });
      show(pick);
    })
    .catch(() => { // the stable files the page was published with stay, under their own name
      channels.forEach((tab) => {
        tab.hidden = tab.dataset.channel !== "stable";
        tab.setAttribute("aria-selected", String(!tab.hidden));
      });
    });
})();
