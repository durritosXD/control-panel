(function () {
  // Attach CSRF token automatically to every HTMX request.
  document.addEventListener("htmx:configRequest", function (evt) {
    const meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) {
      evt.detail.headers["X-CSRF-Token"] = meta.content;
    }
  });

  // Live host telemetry via Server-Sent Events on the dashboard.
  function startTelemetry() {
    const marker = document.getElementById("telemetry-root");
    if (!marker) return;

    const dot = document.getElementById("sse-dot");
    const statusText = document.getElementById("sse-status");
    const es = new EventSource("/api/telemetry/stream");

    es.addEventListener("open", function () {
      if (dot) dot.classList.remove("offline");
      if (statusText) statusText.textContent = "live";
    });

    es.addEventListener("error", function () {
      if (dot) dot.classList.add("offline");
      if (statusText) statusText.textContent = "reconnecting";
    });

    es.addEventListener("telemetry", function (evt) {
      let s;
      try { s = JSON.parse(evt.data); } catch (_) { return; }

      setText("m-cpu", s.supported ? s.cpu_percent.toFixed(1) + "%" : "n/a");
      setText("m-load", s.supported ? "load " + s.load_1.toFixed(2) + " / " + s.load_5.toFixed(2) + " / " + s.load_15.toFixed(2) : "Linux /proc required");
      setBar("b-cpu", s.cpu_percent);

      if (s.supported && s.mem_total_mb > 0) {
        setText("m-mem", s.mem_percent.toFixed(1) + "%");
        setText("m-mem-sub", s.mem_used_mb + " / " + s.mem_total_mb + " MiB  (swap " + s.swap_used_mb + "/" + s.swap_total_mb + " MiB)");
        setBar("b-mem", s.mem_percent);
      } else {
        setText("m-mem", "n/a");
      }

      setText("m-uptime", s.uptime_human || "-");
      setText("m-ts", new Date(s.timestamp).toLocaleTimeString());

      const diskBox = document.getElementById("disk-list");
      if (diskBox && Array.isArray(s.disks)) {
        diskBox.innerHTML = "";
        s.disks.forEach(function (d) {
          const row = document.createElement("div");
          row.className = "disk-row";
          const head = document.createElement("div");
          head.className = "disk-head";
          const p = document.createElement("span");
          p.textContent = d.path;
          const info = document.createElement("span");
          info.className = "muted";
          info.textContent = d.ok ? (d.used_gb.toFixed(1) + " / " + d.total_gb.toFixed(1) + " GB (" + d.percent.toFixed(1) + "%)") : "unavailable";
          head.appendChild(p);
          head.appendChild(info);
          row.appendChild(head);

          if (d.ok) {
            const track = document.createElement("div");
            track.className = "bar-track";
            const fill = document.createElement("div");
            fill.className = "bar-fill" + (d.percent >= 90 ? " bad" : d.percent >= 75 ? " warn" : "");
            fill.style.width = Math.min(100, Math.max(0, d.percent)) + "%";
            track.appendChild(fill);
            row.appendChild(track);
          }
          diskBox.appendChild(row);
        });
      }
    });

    window.addEventListener("beforeunload", function () { es.close(); });
  }

  function setText(id, val) {
    const el = document.getElementById(id);
    if (el) el.textContent = val;
  }

  function setBar(id, pct) {
    const el = document.getElementById(id);
    if (!el) return;
    const clamped = Math.min(100, Math.max(0, Number(pct) || 0));
    el.style.width = clamped + "%";
    el.className = "bar-fill" + (clamped >= 90 ? " bad" : clamped >= 75 ? " warn" : "");
  }

  // Live Docker log viewer modal via EventSource.
  let logES = null;
  function openLogs(id, name) {
    closeLogs();
    const modal = document.getElementById("log-modal");
    const title = document.getElementById("log-modal-title");
    const out = document.getElementById("log-output");
    if (!modal || !out) return;
    title.textContent = "logs: " + (name || id);
    out.textContent = "";
    modal.classList.add("open");

    logES = new EventSource("/api/containers/" + encodeURIComponent(id) + "/logs?tail=250");
    logES.onmessage = function (evt) {
      let line;
      try { line = JSON.parse(evt.data); } catch (_) { line = evt.data; }
      out.textContent += line + "\n";
      const follow = document.getElementById("log-follow");
      if (!follow || follow.checked) {
        out.scrollTop = out.scrollHeight;
      }
    };
    logES.addEventListener("stream_error", function (evt) {
      let line;
      try { line = JSON.parse(evt.data); } catch (_) { line = evt.data; }
      out.textContent += line + "\n";
    });
  }

  function closeLogs() {
    if (logES) {
      logES.close();
      logES = null;
    }
    const modal = document.getElementById("log-modal");
    if (modal) modal.classList.remove("open");
  }

  document.addEventListener("click", function (evt) {
    const logBtn = evt.target.closest("[data-open-logs]");
    if (logBtn) {
      openLogs(logBtn.getAttribute("data-open-logs"), logBtn.getAttribute("data-log-name"));
      return;
    }
    if (evt.target.closest("[data-close-logs]") || evt.target.id === "log-modal") {
      closeLogs();
      return;
    }
    if (evt.target.closest("[data-clear-logs]")) {
      const out = document.getElementById("log-output");
      if (out) out.textContent = "";
      return;
    }
    const tabBtn = evt.target.closest("[data-stack-tab]");
    if (tabBtn) {
      const target = tabBtn.getAttribute("data-stack-tab");
      document.querySelectorAll("[data-stack-tab]").forEach(function (b) {
        b.classList.toggle("active", b === tabBtn);
      });
      document.querySelectorAll("[data-stack-pane]").forEach(function (p) {
        p.style.display = p.getAttribute("data-stack-pane") === target ? "block" : "none";
      });
      return;
    }
    const stackBtn = evt.target.closest(".stack-item");
    if (stackBtn) {
      document.querySelectorAll(".stack-item").forEach(function (b) {
        b.classList.toggle("active", b === stackBtn);
      });
    }
  });

  document.addEventListener("keydown", function (evt) {
    if (evt.key === "Escape") closeLogs();
  });

  document.addEventListener("DOMContentLoaded", startTelemetry);
})();
