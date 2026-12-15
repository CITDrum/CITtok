// CITtok front end: feed playback, reactions, reports and upload progress.
// Plain JS, no build step. Every feature falls back to normal form posts.
(function () {
  "use strict";

  // ----- Feed: play the clip on screen, pause the rest, loop like Vine -----
  var feed = document.getElementById("feed");
  if (feed) {
    var muted = true;
    var videos = Array.prototype.slice.call(feed.querySelectorAll("video"));

    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        var v = e.target;
        if (e.isIntersecting && e.intersectionRatio >= 0.6) {
          v.muted = muted;
          v.preload = "auto";
          var p = v.play();
          if (p && p.catch) p.catch(function () {});
          // Warm up the next clip so swiping feels instant.
          var i = videos.indexOf(v);
          if (videos[i + 1]) videos[i + 1].preload = "metadata";
        } else {
          v.pause();
        }
      });
    }, { threshold: [0, 0.6] });
    videos.forEach(function (v) {
      io.observe(v);
      // Tap the video to pause or resume.
      v.addEventListener("click", function () { v.paused ? v.play() : v.pause(); });
    });

    // Subtitles: one CC switch for the whole feed, remembered on this device.
    var subsOn = localStorage.getItem("cittok-subs") !== "off";
    var applySubs = function () {
      videos.forEach(function (v) {
        for (var i = 0; i < v.textTracks.length; i++) v.textTracks[i].mode = subsOn ? "showing" : "hidden";
      });
      feed.querySelectorAll(".cc").forEach(function (x) {
        x.classList.toggle("on", subsOn);
        x.setAttribute("aria-pressed", subsOn ? "true" : "false");
        x.setAttribute("aria-label", subsOn ? "Subtitles on" : "Subtitles off");
      });
    };
    applySubs();
    // Lift subtitles above the title and caption at the bottom of each clip.
    feed.querySelectorAll("track").forEach(function (t) {
      t.addEventListener("load", function () {
        var cues = t.track.cues || [];
        for (var i = 0; i < cues.length; i++) { cues[i].snapToLines = false; cues[i].line = 68; }
      });
    });

    // One sound toggle for the whole feed.
    feed.addEventListener("click", function (e) {
      if (e.target.closest(".cc")) {
        subsOn = !subsOn;
        try { localStorage.setItem("cittok-subs", subsOn ? "on" : "off"); } catch (err) {}
        applySubs();
        return;
      }
      var b = e.target.closest(".sound");
      if (!b) return;
      muted = !muted;
      videos.forEach(function (v) { v.muted = muted; });
      feed.querySelectorAll(".sound").forEach(function (x) {
        x.textContent = muted ? "🔇" : "🔊";
        x.setAttribute("aria-label", muted ? "Turn sound on" : "Turn sound off");
      });
    });
  }

  // ----- Installable app: register the service worker (needs HTTPS or
  // localhost) and show an Install button where the browser offers one.
  if ("serviceWorker" in navigator && window.isSecureContext) {
    navigator.serviceWorker.register("/sw.js").catch(function () {});
  }
  var installBtn = document.getElementById("install-app");
  var installEvent = null;
  window.addEventListener("beforeinstallprompt", function (e) {
    e.preventDefault();
    installEvent = e;
    if (installBtn) installBtn.hidden = false;
  });
  window.addEventListener("appinstalled", function () {
    installEvent = null;
    if (installBtn) installBtn.hidden = true;
  });
  if (installBtn) installBtn.addEventListener("click", function () {
    if (!installEvent) return;
    installEvent.prompt();
    installEvent.userChoice.then(function () { installEvent = null; installBtn.hidden = true; });
  });

  // Reactions and reports without reloading the page (feed and video pages).
  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (form.classList.contains("react")) {
      e.preventDefault();
      post(form).then(function (data) {
        var actions = form.closest(".actions");
        actions.querySelectorAll("form.react").forEach(function (f) {
          var emoji = f.querySelector("input[name=emoji]").value;
          var n = data.counts[emoji] || 0;
          f.querySelector(".count").textContent = n ? n : "";
        });
        form.querySelector("button").classList.toggle("on", data.on);
      });
    } else if (form.dataset.confirm) {
      if (!window.confirm(form.dataset.confirm)) e.preventDefault();
    }
  });

  // Reports: pick a reason in a pop-up, then send it without leaving the
  // page. Without JavaScript the flag opens a separate report page.
  var dialog = document.getElementById("report-dialog");
  document.addEventListener("click", function (e) {
    var link = e.target.closest("[data-report]");
    if (!link || !dialog || !dialog.showModal) return;
    e.preventDefault();
    var id = link.getAttribute("data-report");
    dialog.returnValue = "";
    dialog.showModal();
    dialog.onclose = function () {
      if (dialog.returnValue !== "send") return;
      var picked = dialog.querySelector("input[name=reason]:checked");
      var body = new FormData();
      body.append("reason", picked ? picked.value : "");
      send("/v/" + encodeURIComponent(id) + "/report", body).then(function (data) {
        if (data.hidden) {
          var clip = link.closest(".clip");
          if (!clip) { window.location.href = "/?notice=hidden"; return; }
          clip.remove();
          toast("Thanks. That video is hidden until the admin reviews it.");
        } else {
          link.classList.add("done");
          link.removeAttribute("data-report");
          link.removeAttribute("href");
          toast("Thanks. The admin will take a look.");
        }
      });
    };
  });

  function post(form) {
    return send(form.action, new FormData(form));
  }

  function send(url, body) {
    return fetch(url, {
      method: "POST",
      body: body,
      headers: { Accept: "application/json" },
      credentials: "same-origin"
    }).then(function (r) {
      if (!r.ok) throw new Error("request failed");
      return r.json();
    }).catch(function () {
      toast("That didn't work. Check your connection and try again.");
      throw new Error("failed");
    });
  }

  function toast(msg) {
    var t = document.createElement("p");
    t.className = "toast";
    t.textContent = msg;
    document.body.appendChild(t);
    setTimeout(function () { t.remove(); }, 3500);
  }

  // ----- Upload: send big videos in chunks that survive a dropped
  // connection. If the page is reloaded, picking the same file again carries
  // on where it stopped. Without fetch/File.slice the form posts normally.
  var up = document.getElementById("upload-form");
  if (up && window.fetch && window.Blob && Blob.prototype.slice && window.localStorage) {
    var bar = document.getElementById("progress");
    var btn = up.querySelector("button[type=submit]");
    var info = document.createElement("p");
    info.className = "upload-status";
    info.setAttribute("aria-live", "polite");
    bar.parentNode.insertBefore(info, bar.nextSibling);

    var busy = false;
    window.addEventListener("beforeunload", function (e) {
      if (busy) { e.preventDefault(); e.returnValue = ""; }
    });

    var recorder = setupRecorder(up);

    up.addEventListener("submit", function (e) {
      var file = recorder.file() || up.elements.file.files[0];
      if (!file) return; // let the browser show "please choose a file"
      e.preventDefault();
      busy = true;
      btn.disabled = true;
      btn.textContent = "Uploading…";
      bar.hidden = false;
      bar.value = 0;
      upload(file).then(function (url) {
        busy = false;
        window.location.href = url;
      }, function (err) {
        busy = false;
        btn.disabled = false;
        btn.textContent = "Upload";
        info.textContent = "";
        bar.hidden = true;
        showError(err.message || "The upload didn't work. Please try again.");
      });
    });

    // Subtitles are sent when the upload starts, so a resumed upload has
    // already got them.
    var key = function (f) { return "cittok-upload:" + f.name + ":" + f.size + ":" + f.lastModified; };

    function showError(msg) {
      var p = up.parentNode.querySelector(".error");
      if (!p) {
        p = document.createElement("p");
        p.className = "error";
        up.parentNode.insertBefore(p, up);
      }
      p.textContent = msg;
      p.scrollIntoView({ block: "center" });
    }

    function api(method, url, body, headers) {
      headers = headers || {};
      headers.Accept = "application/json";
      return fetch(url, { method: method, body: body, headers: headers, credentials: "same-origin" })
        .then(function (r) {
          return r.json().catch(function () { return {}; }).then(function (data) {
            data.httpStatus = r.status;
            return data;
          });
        });
    }

    function mb(n) {
      return n >= 1e9 ? (n / 1e9).toFixed(2) + " GB" : Math.round(n / 1e6) + " MB";
    }

    function wait(ms) { return new Promise(function (ok) { setTimeout(ok, ms); }); }

    // start resumes an earlier upload of the same file, or begins a new one.
    function start(file) {
      var token = localStorage.getItem(key(file));
      var fresh = function () {
        var body = new FormData();
        ["title", "caption", "nickname"].forEach(function (n) { body.append(n, up.elements[n].value); });
        var subs = up.elements.subtitles && up.elements.subtitles.files[0];
        if (subs) body.append("subtitles", subs, subs.name);
        body.append("filename", file.name);
        body.append("type", file.type);
        body.append("size", String(file.size));
        return api("POST", "/upload/sessions", body).then(function (d) {
          if (!d.token) throw new Error(d.error || "The upload didn't start. Please try again.");
          localStorage.setItem(key(file), d.token);
          d.resumed = false;
          return d;
        });
      };
      if (!token) return fresh();
      return api("GET", "/upload/sessions/" + encodeURIComponent(token)).then(function (d) {
        if (d.httpStatus !== 200 || d.size !== file.size) {
          localStorage.removeItem(key(file));
          return fresh();
        }
        d.token = token;
        d.resumed = d.offset > 0;
        return d;
      });
    }

    function upload(file) {
      var t0 = Date.now(), sent0 = 0;
      return start(file).then(function (s) {
        var offset = s.offset, chunk = s.chunk || 8388608, failures = 0;
        var url = "/upload/sessions/" + encodeURIComponent(s.token);
        if (s.resumed) { sent0 = offset; }
        var progress = function (note) {
          bar.value = file.size ? Math.floor((offset / file.size) * 100) : 100;
          var rate = (offset - sent0) / Math.max(1, (Date.now() - t0) / 1000);
          var left = rate > 0 ? Math.ceil((file.size - offset) / rate) : 0;
          var eta = left > 90 ? "about " + Math.round(left / 60) + " min left" : left > 0 ? "about " + left + " s left" : "";
          info.textContent = (note ? note + " " : "") + mb(offset) + " of " + mb(file.size) +
            (eta && !note ? " · " + eta : "");
        };
        progress(s.resumed ? "Picking up where it stopped:" : "");

        var step = function () {
          if (offset >= file.size) {
            info.textContent = "Finishing…";
            return api("POST", url + "/finish").then(function (d) {
              if (d.url) { localStorage.removeItem(key(file)); return d.url; }
              if (d.httpStatus === 409 && typeof d.offset === "number") { offset = d.offset; return step(); }
              throw new Error(d.error || "The upload didn't finish. Please try again.");
            });
          }
          var piece = file.slice(offset, Math.min(file.size, offset + chunk));
          return api("PUT", url + "?offset=" + offset, piece, { "Content-Type": "application/octet-stream" })
            .then(function (d) {
              if (typeof d.offset === "number" && (d.httpStatus === 200 || d.httpStatus === 409)) {
                offset = d.offset;
                failures = 0;
                progress("");
                return step();
              }
              if (d.httpStatus === 404) localStorage.removeItem(key(file));
              if (d.httpStatus >= 400 && d.httpStatus < 500 && d.httpStatus !== 408 && d.httpStatus !== 429) {
                throw new Error(d.error || "The upload didn't work. Please try again.");
              }
              if (d.httpStatus === 507) throw new Error(d.error);
              throw new Error("retry");
            })
            .catch(function (err) {
              if (err.message !== "retry" && !(err instanceof TypeError)) throw err;
              // Network trouble: wait, ask the server how much it has, go on.
              failures++;
              if (failures > 40) throw new Error("Lost the connection to the server. Pick the same file again later to carry on.");
              var delay = Math.min(30000, 1000 * Math.pow(2, Math.min(failures - 1, 5)));
              info.textContent = "Connection lost. Trying again in " + Math.round(delay / 1000) + " s… (" + mb(offset) + " of " + mb(file.size) + " saved)";
              return wait(delay).then(function () {
                return api("GET", url).then(function (d) {
                  if (d.httpStatus === 404) {
                    localStorage.removeItem(key(file));
                    throw new Error(d.error || "That upload has expired. Please start again.");
                  }
                  if (typeof d.offset === "number") offset = d.offset;
                  return step();
                }, function () { return step(); });
              });
            });
        };
        return step();
      });
    }
  }
  // ----- Record a video with the camera, right on the upload page. -----
  // Browsers only allow the camera on HTTPS pages (and on localhost). Where
  // that isn't available, phones and tablets can still open their camera
  // app from the file picker.
  function setupRecorder(form) {
    var none = { file: function () { return null; } };
    var btn = document.getElementById("record-btn");
    var note = document.getElementById("record-note");
    var box = document.getElementById("recorder");
    var fileInput = form.elements.file;
    if (!btn || !box) return none;
    var canRecord = !!(navigator.mediaDevices && navigator.mediaDevices.getUserMedia && window.MediaRecorder);
    var touch = window.matchMedia && window.matchMedia("(pointer: coarse)").matches;

    if (!canRecord) {
      var cam = document.getElementById("file-camera");
      if (touch && cam) {
        // Opens the phone's own camera app; the clip comes back as a file.
        var camFile = null;
        var done = document.getElementById("recorded");
        btn.hidden = false;
        btn.addEventListener("click", function () { cam.click(); });
        cam.addEventListener("change", function () {
          if (!cam.files[0]) return;
          camFile = cam.files[0];
          fileInput.required = false;
          fileInput.value = "";
          done.hidden = false;
          done.textContent = "🎥 Your recording is ready (" + (camFile.size / 1e6).toFixed(1) + " MB). Press Upload to send it.";
        });
        fileInput.addEventListener("change", function () {
          if (fileInput.files[0]) { camFile = null; done.hidden = true; fileInput.required = true; }
        });
        return { file: function () { return camFile; } };
      } else if (!window.isSecureContext) {
        note.hidden = false;
        note.textContent = "Recording from the camera here needs the site to be opened with https:// (ask the admin). You can still record with another app and upload the file.";
      }
      return none;
    }

    var view = document.getElementById("rec-view");
    var time = document.getElementById("rec-time");
    var b = {
      start: document.getElementById("rec-start"), stop: document.getElementById("rec-stop"),
      use: document.getElementById("rec-use"), again: document.getElementById("rec-again"),
      flip: document.getElementById("rec-flip"), close: document.getElementById("rec-close")
    };
    var recorded = document.getElementById("recorded");
    var stream = null, rec = null, chunks = [], blob = null, chosen = null, facing = "user", timer = null, t0 = 0;

    var types = ["video/mp4;codecs=avc1,mp4a", "video/mp4", "video/webm;codecs=vp9,opus", "video/webm;codecs=vp8,opus", "video/webm"];
    var mime = "";
    for (var i = 0; i < types.length; i++) {
      if (MediaRecorder.isTypeSupported && MediaRecorder.isTypeSupported(types[i])) { mime = types[i]; break; }
    }

    var show = function (state) {
      b.start.hidden = state !== "ready";
      b.stop.hidden = state !== "recording";
      b.use.hidden = b.again.hidden = state !== "review";
      b.flip.hidden = state !== "ready" || !multiCam;
    };
    var multiCam = false;

    var stopCamera = function () {
      if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
      stream = null;
    };
    var clock = function () {
      var s = Math.floor((Date.now() - t0) / 1000);
      time.textContent = "● " + Math.floor(s / 60) + ":" + ("0" + (s % 60)).slice(-2);
    };
    var openCamera = function () {
      stopCamera();
      time.textContent = "Starting the camera…";
      return navigator.mediaDevices.getUserMedia({
        video: { facingMode: facing, width: { ideal: 1280 }, height: { ideal: 720 } }, audio: true
      }).then(function (s) {
        stream = s;
        view.removeAttribute("src");
        view.srcObject = s;
        view.muted = true;
        view.controls = false;
        view.play().catch(function () {});
        time.textContent = "";
        show("ready");
        return navigator.mediaDevices.enumerateDevices().then(function (d) {
          multiCam = d.filter(function (x) { return x.kind === "videoinput"; }).length > 1;
          show("ready");
        }).catch(function () {});
      }, function (err) {
        time.textContent = err && err.name === "NotAllowedError"
          ? "The camera is blocked. Allow camera and microphone for this site in the browser, then try again."
          : "Couldn't start the camera. Is another app using it?";
        show("none");
      });
    };

    btn.hidden = false;
    btn.addEventListener("click", function () {
      box.hidden = false;
      btn.hidden = true;
      box.scrollIntoView({ block: "center" });
      openCamera();
    });
    b.flip.addEventListener("click", function () {
      facing = facing === "user" ? "environment" : "user";
      openCamera();
    });
    b.start.addEventListener("click", function () {
      if (!stream) return;
      chunks = [];
      try {
        rec = new MediaRecorder(stream, mime ? { mimeType: mime, videoBitsPerSecond: 2500000 } : undefined);
      } catch (err) {
        rec = new MediaRecorder(stream);
      }
      rec.ondataavailable = function (e) { if (e.data && e.data.size) chunks.push(e.data); };
      rec.onstop = function () {
        clearInterval(timer);
        var type = (rec.mimeType || mime || "video/webm").split(";")[0];
        blob = new Blob(chunks, { type: type });
        stopCamera();
        view.srcObject = null;
        view.src = URL.createObjectURL(blob);
        view.muted = false;
        view.controls = true;
        view.loop = true;
        view.play().catch(function () {});
        time.textContent = "Recorded " + time.textContent.replace("● ", "") + ". Watch it back, then use it or record again.";
        show("review");
      };
      rec.start(1000);
      t0 = Date.now();
      clock();
      timer = setInterval(clock, 500);
      show("recording");
    });
    b.stop.addEventListener("click", function () { if (rec && rec.state !== "inactive") rec.stop(); });
    b.again.addEventListener("click", function () {
      if (view.src) URL.revokeObjectURL(view.src);
      view.removeAttribute("src");
      blob = null;
      openCamera();
    });
    b.use.addEventListener("click", function () {
      var ext = blob.type.indexOf("mp4") >= 0 ? ".mp4" : ".webm";
      var stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, "-");
      chosen = new File([blob], "recording-" + stamp + ext, { type: blob.type, lastModified: Date.now() });
      fileInput.required = false;
      fileInput.value = "";
      recorded.hidden = false;
      recorded.textContent = "🎥 Your recording is ready (" + (blob.size / 1e6).toFixed(1) + " MB). Add a title if you like, then press Upload.";
      view.pause();
      box.hidden = true;
      btn.hidden = false;
      btn.textContent = "🎥 Record a new one";
    });
    b.close.addEventListener("click", function () {
      if (rec && rec.state !== "inactive") { rec.onstop = null; rec.stop(); clearInterval(timer); }
      stopCamera();
      view.pause();
      box.hidden = true;
      btn.hidden = false;
    });
    // Picking a file replaces the recording.
    fileInput.addEventListener("change", function () {
      if (fileInput.files[0]) {
        chosen = null;
        recorded.hidden = true;
        fileInput.required = true;
      }
    });
    return { file: function () { return chosen; } };
  }
})();
