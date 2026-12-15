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

    // One sound toggle for the whole feed.
    feed.addEventListener("click", function (e) {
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
    } else if (form.classList.contains("report")) {
      e.preventDefault();
      if (!window.confirm("Report this video to the admin?")) return;
      post(form).then(function (data) {
        if (data.hidden) {
          var clip = form.closest(".clip");
          if (!clip) { window.location.href = "/?notice=hidden"; return; }
          clip.remove();
          toast("Thanks. That video is hidden until the admin reviews it.");
        } else {
          form.querySelector("button").disabled = true;
          toast("Thanks. The admin will take a look.");
        }
      });
    }
  });

  function post(form) {
    return fetch(form.action, {
      method: "POST",
      body: new FormData(form),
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

  // ----- Upload: show progress for big files -----
  var up = document.getElementById("upload-form");
  if (up && window.XMLHttpRequest) {
    up.addEventListener("submit", function (e) {
      e.preventDefault();
      var bar = document.getElementById("progress");
      var btn = up.querySelector("button[type=submit]");
      bar.hidden = false;
      btn.disabled = true;
      btn.textContent = "Uploading…";
      var xhr = new XMLHttpRequest();
      xhr.open("POST", up.action);
      xhr.upload.onprogress = function (ev) {
        if (ev.lengthComputable) bar.value = Math.round((ev.loaded / ev.total) * 100);
      };
      xhr.onload = function () {
        // The server redirects to the status page on success, or returns the
        // form with an error message.
        if (xhr.responseURL && xhr.responseURL.indexOf("/status/") !== -1) {
          window.location.href = xhr.responseURL;
        } else {
          document.open();
          document.write(xhr.responseText);
          document.close();
        }
      };
      xhr.onerror = function () {
        btn.disabled = false;
        btn.textContent = "Upload";
        bar.hidden = true;
        toast("The upload was interrupted. Please try again.");
      };
      xhr.send(new FormData(up));
    });
  }
})();
