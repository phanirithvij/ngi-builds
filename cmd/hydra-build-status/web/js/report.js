(() => {
  // Populate per-arch percentage health meters.
  document.querySelectorAll(".health-meter").forEach((m) => {
    const ok = Number(m.dataset.meterOk) || 0;
    const fail = Number(m.dataset.meterFail) || 0;
    const ev = Number(m.dataset.meterEval) || 0;
    const dep = Number(m.dataset.meterDep) || 0;
    const total = ok + fail + ev + dep || 1;
    const pct = ((ok / total) * 100).toFixed(1);
    m.querySelector(".meter-track").innerHTML =
      `<div class="meter-seg m-ok" style="width:${(ok / total) * 100}%"></div>` +
      `<div class="meter-seg m-fail" style="width:${(fail / total) * 100}%"></div>` +
      `<div class="meter-seg m-eval" style="width:${(ev / total) * 100}%"></div>` +
      `<div class="meter-seg m-dep" style="width:${(dep / total) * 100}%"></div>`;
    m.querySelector(".meter-pct").textContent = `${pct}% passing`;
  });

  const qInput = document.getElementById("qInput");
  const sortToggle = document.getElementById("sortToggle");
  const filterBtns = document.querySelectorAll("[data-status-filter]");
  const globalBtns = document.querySelectorAll("[data-global-kind]");
  const archControllers = new Map();
  const crossPkg = document.getElementById("crossPkg");
  const crossState = document.getElementById("crossState");
  const crossGrid = document.getElementById("crossGrid");
  const initialCrossHTML = crossGrid.innerHTML;

  let activeKind = "all";
  let hydrating = true;
  let pinnedPkg = "";
  let pinnedArch = "";
  let activeInspectArch = "";
  let lastPointerType = "mouse";

  const STORAGE_KEY = "ngi-builds-ui-v1";
  const VALID_KINDS = ["ok", "fail", "eval", "dep"];
  const VALID_ISSUE_FILTERS = ["all", "fail", "eval", "dep"];

  function resetStoredState() {
    try {
      window.localStorage.removeItem(STORAGE_KEY);
    } catch (_) {}
  }

  function loadStoredState() {
    let raw = null;
    try {
      raw = window.localStorage.getItem(STORAGE_KEY);
    } catch (_) {
      return null;
    }
    if (!raw) return null;

    try {
      const data = JSON.parse(raw);
      if (!data || typeof data !== "object" || Array.isArray(data) || data.v !== 1) {
        resetStoredState();
        return null;
      }

      const clean = { v: 1, sort: "issues", issueFilter: "all", archKinds: {}, openBlocks: {} };

      if (data.sort !== undefined) {
        if (data.sort !== "issues" && data.sort !== "alpha") {
          resetStoredState();
          return null;
        }
        clean.sort = data.sort;
      }

      if (data.issueFilter !== undefined) {
        if (!VALID_ISSUE_FILTERS.includes(data.issueFilter)) {
          resetStoredState();
          return null;
        }
        clean.issueFilter = data.issueFilter;
      }

      if (data.archKinds !== undefined) {
        if (!data.archKinds || typeof data.archKinds !== "object" || Array.isArray(data.archKinds)) {
          resetStoredState();
          return null;
        }
        for (const [arch, kinds] of Object.entries(data.archKinds)) {
          if (!Array.isArray(kinds) || kinds.some((k) => typeof k !== "string" || !VALID_KINDS.includes(k))) {
            resetStoredState();
            return null;
          }
          clean.archKinds[arch] = Array.from(new Set(kinds));
        }
      }

      if (data.openBlocks !== undefined) {
        if (!data.openBlocks || typeof data.openBlocks !== "object" || Array.isArray(data.openBlocks)) {
          resetStoredState();
          return null;
        }
        for (const [block, isOpen] of Object.entries(data.openBlocks)) {
          if (typeof isOpen !== "boolean") {
            resetStoredState();
            return null;
          }
          clean.openBlocks[block] = isOpen;
        }
      }

      return clean;
    } catch (_) {
      resetStoredState();
      return null;
    }
  }

  function saveStoredState() {
    if (hydrating) return;
    try {
      const archKinds = {};
      archControllers.forEach((ctrl, arch) => {
        archKinds[arch] = VALID_KINDS.filter((k) => ctrl.enabled.has(k));
      });
      const openBlocks = {};
      document.querySelectorAll(".arch-pane[data-arch], [data-block]").forEach((p) => {
        const key = p.dataset.arch || p.dataset.block;
        if (key) openBlocks[key] = Boolean(p.open);
      });
      const payload = {
        v: 1,
        sort: sortToggle.dataset.mode === "alpha" ? "alpha" : "issues",
        issueFilter: VALID_ISSUE_FILTERS.includes(activeKind) ? activeKind : "all",
        archKinds,
        openBlocks,
      };
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(payload));
    } catch (_) {}
  }

  function hideColumnCursors() {
    document.querySelectorAll(".col-cursor").forEach((c) => {
      c.style.display = "none";
    });
  }

  function positionColumnCursor(pkg, targetArch) {
    hideColumnCursors();
    if (!pkg) return;

    let pane = targetArch ? document.querySelector(`.arch-pane[data-arch="${CSS.escape(targetArch)}"]`) : null;
    if (!pane || !pane.open) {
      pane = Array.from(document.querySelectorAll(".arch-pane[open]")).find((p) => {
        const cells = p.querySelectorAll(`.sl[data-pkg="${CSS.escape(pkg)}"]:not(.col-hidden)`);
        return cells.length > 0;
      }) || null;
    }
    if (!pane || !pane.open) return;

    const wrap = pane.querySelector(".rows-wrap");
    const cursor = wrap.querySelector(".col-cursor");
    const cells = Array.from(wrap.querySelectorAll(`.sl[data-pkg="${CSS.escape(pkg)}"]:not(.col-hidden)`));
    if (!cursor || cells.length === 0) return;

    const wrapRect = wrap.getBoundingClientRect();
    let minLeft = Infinity;
    let maxRight = -Infinity;
    let minTop = Infinity;
    let maxBottom = -Infinity;
    cells.forEach((el) => {
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0) return;
      minLeft = Math.min(minLeft, r.left);
      maxRight = Math.max(maxRight, r.right);
      minTop = Math.min(minTop, r.top);
      maxBottom = Math.max(maxBottom, r.bottom);
    });
    if (!Number.isFinite(minLeft)) return;

    cursor.style.left = `${minLeft - wrapRect.left + wrap.scrollLeft - 2}px`;
    cursor.style.top = `${minTop - wrapRect.top - 2}px`;
    cursor.style.width = `${Math.max(4, maxRight - minLeft + 4)}px`;
    cursor.style.height = `${maxBottom - minTop + 4}px`;
    cursor.style.display = "block";
  }

  function colorClass(kind) {
    if (kind === "ok") return "ok-c";
    if (kind === "fail") return "fail-c";
    if (kind === "eval") return "eval-c";
    if (kind === "dep") return "dep-c";
    return "";
  }

  function inspectPkg(pkg, pinned, targetArch = "") {
    document.querySelectorAll(".sl.cross").forEach((el) => el.classList.remove("cross"));
    activeInspectArch = targetArch;
    if (!pkg) {
      hideColumnCursors();
      crossPkg.textContent = "Hover or tap a tick to inspect a package";
      crossState.textContent = "";
      crossGrid.innerHTML = initialCrossHTML;
      return;
    }
    crossPkg.textContent = pkg;
    crossState.textContent = pinned ? "[PINNED · clear]" : "[HOVER · tap/click to pin]";

    const byArch = new Map();
    document.querySelectorAll(`.sl[data-pkg="${CSS.escape(pkg)}"]`).forEach((el) => {
      const arch = el.closest(".arch-pane").dataset.arch;
      if (!targetArch || arch === targetArch) {
        el.classList.add("cross");
      }
      const ch = el.closest(".slashes").dataset.channel;
      if (!byArch.has(arch)) byArch.set(arch, []);
      byArch.get(arch).push({
        ch,
        kind: el.dataset.kind,
        status: el.dataset.status,
        href: el.tagName === "A" ? el.href : ""
      });
    });

    let html = "";
    byArch.forEach((items, arch) => {
      html += `<div class="mini-card"><div class="mini-arch">${arch}</div>`;
      items.forEach((it) => {
        const cls = colorClass(it.kind);
        const label = it.href ? `<a href="${it.href}" target="_blank" rel="noopener">${it.status}</a>` : it.status;
        html += `<div class="mini-row"><span>${it.ch}</span><span class="${cls}">${label}</span></div>`;
      });
      html += `</div>`;
    });
    crossGrid.innerHTML = html;
    positionColumnCursor(pkg, targetArch);
  }

  function syncGlobalButtons() {
    globalBtns.forEach((btn) => {
      const kind = btn.dataset.globalKind;
      const anyOn = Array.from(archControllers.values()).some((c) => c.enabled.has(kind));
      btn.classList.toggle("off", !anyOn);
      btn.setAttribute("aria-pressed", String(anyOn));
    });
  }

  document.querySelectorAll(".arch-pane").forEach((pane) => {
    const arch = pane.dataset.arch;
    const rowsWrap = pane.querySelector(".rows-wrap");
    const origCols = Number(rowsWrap.dataset.origCols) || 0;
    const enabledKinds = new Set(["ok", "fail", "eval", "dep"]);

    function updatePane() {
      const allEnabled = enabledKinds.size === 4;
      const visiblePkgs = new Set();
      pane.querySelectorAll(".sl").forEach((el) => {
        if (allEnabled || enabledKinds.has(el.dataset.kind)) {
          visiblePkgs.add(el.dataset.pkg);
        }
      });
      pane.querySelectorAll(".sl").forEach((el) => {
        const keepCol = visiblePkgs.has(el.dataset.pkg);
        el.classList.toggle("col-hidden", !keepCol);
      });
      rowsWrap.style.setProperty("--cols", String(Math.max(1, allEnabled ? origCols : visiblePkgs.size)));
    }

    function setKind(kind, on) {
      if (on) enabledKinds.add(kind);
      else enabledKinds.delete(kind);
      const btn = pane.querySelector(`[data-toggle-kind="${kind}"]`);
      if (btn) {
        btn.classList.toggle("off", !on);
        btn.setAttribute("aria-pressed", String(on));
      }
      updatePane();
    }

    archControllers.set(arch, { enabled: enabledKinds, setKind });

    pane.querySelectorAll("[data-toggle-kind]").forEach((btn) => {
      btn.addEventListener("click", (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        const kind = btn.dataset.toggleKind;
        setKind(kind, !enabledKinds.has(kind));
        syncGlobalButtons();
        applyFilters();
        saveStoredState();
      });
    });
  });

  globalBtns.forEach((btn) => {
    btn.addEventListener("click", () => {
      const kind = btn.dataset.globalKind;
      const anyOn = Array.from(archControllers.values()).some((c) => c.enabled.has(kind));
      const targetOn = !anyOn;
      archControllers.forEach((c) => c.setKind(kind, targetOn));
      syncGlobalButtons();
      applyFilters();
      saveStoredState();
    });
  });

  const gridStack = document.querySelector(".grid-stack");

  document.addEventListener("pointerdown", (ev) => {
    lastPointerType = ev.pointerType || "mouse";
  }, { passive: true });

  gridStack.addEventListener("mouseover", (ev) => {
    if (lastPointerType !== "mouse" || pinnedPkg) return;
    const sl = ev.target.closest(".sl");
    if (sl) {
      const arch = sl.closest(".arch-pane").dataset.arch;
      inspectPkg(sl.dataset.pkg, false, arch);
    }
  });

  gridStack.addEventListener("mouseleave", () => {
    if (lastPointerType === "mouse" && !pinnedPkg) inspectPkg("", false);
  });

  gridStack.addEventListener("touchstart", (ev) => {
    lastPointerType = "touch";
    if (pinnedPkg) return;
    const sl = ev.target.closest(".sl");
    if (sl) {
      const arch = sl.closest(".arch-pane").dataset.arch;
      inspectPkg(sl.dataset.pkg, false, arch);
    }
  }, { passive: true });

  gridStack.addEventListener("touchmove", (ev) => {
    if (pinnedPkg || !ev.touches || ev.touches.length === 0) return;
    const t = ev.touches[0];
    const hit = document.elementFromPoint(t.clientX, t.clientY);
    const sl = hit && hit.closest ? hit.closest(".sl") : null;
    if (sl) {
      const arch = sl.closest(".arch-pane").dataset.arch;
      inspectPkg(sl.dataset.pkg, false, arch);
    }
  }, { passive: true });

  crossState.addEventListener("click", (ev) => {
    if (!pinnedPkg) return;
    ev.preventDefault();
    ev.stopPropagation();
    pinnedPkg = "";
    pinnedArch = "";
    inspectPkg("", false);
  });

  gridStack.addEventListener("click", (ev) => {
    const sl = ev.target.closest(".sl");
    if (!sl) return;
    const pkg = sl.dataset.pkg;
    const arch = sl.closest(".arch-pane").dataset.arch;
    const alreadyPinned = pinnedPkg === pkg && pinnedArch === arch;
    if (lastPointerType !== "mouse" && sl.tagName === "A" && !alreadyPinned) {
      ev.preventDefault();
    }
    pinnedPkg = pkg;
    pinnedArch = arch;
    inspectPkg(pinnedPkg, true, pinnedArch);
  });

  document.querySelectorAll(".arch-pane").forEach((pane) => {
    pane.addEventListener("toggle", () => {
      if (pinnedPkg) positionColumnCursor(pinnedPkg, pinnedArch);
      saveStoredState();
    });
  });

  const crosshairBoxEl = document.getElementById("crosshair");
  if (crosshairBoxEl) {
    crosshairBoxEl.addEventListener("toggle", () => {
      saveStoredState();
    });
  }

  const issuesBoxEl = document.querySelector(".issues-box[data-block='issues']");
  if (issuesBoxEl) {
    issuesBoxEl.addEventListener("toggle", () => {
      saveStoredState();
    });
  }

  window.addEventListener("resize", () => {
    if (pinnedPkg) positionColumnCursor(pinnedPkg, pinnedArch);
  });

  function applyFilters() {
    const q = qInput.value.trim().toLowerCase();
    document.querySelectorAll(".sl").forEach((el) => {
      const match = !q || el.dataset.pkg.toLowerCase().includes(q);
      el.classList.toggle("dim", !match);
    });
    document.querySelectorAll("#issTbl tbody tr").forEach((tr) => {
      const pkgOk = !q || tr.dataset.pkg.toLowerCase().includes(q);
      const kindOk = activeKind === "all" || tr.dataset.kind === activeKind;
      const ctrl = archControllers.get(tr.dataset.arch);
      const archEnabled = !ctrl || ctrl.enabled.has(tr.dataset.kind);
      tr.style.display = pkgOk && kindOk && archEnabled ? "" : "none";
    });
    if (pinnedPkg) positionColumnCursor(pinnedPkg, pinnedArch);
  }

  qInput.addEventListener("input", applyFilters);
  qInput.addEventListener("search", applyFilters);
  qInput.addEventListener("change", applyFilters);

  function applySort(mode) {
    const cleanMode = mode === "alpha" ? "alpha" : "issues";
    sortToggle.dataset.mode = cleanMode;
    sortToggle.textContent = cleanMode === "issues" ? "sort:issues" : "sort:alpha";
    sortToggle.classList.toggle("active", cleanMode === "issues");
    document.querySelectorAll(".slashes").forEach((row) => {
      const nodes = Array.from(row.children);
      nodes.sort((a, b) => Number(a.dataset[cleanMode === "issues" ? "issue" : "alpha"]) - Number(b.dataset[cleanMode === "issues" ? "issue" : "alpha"]));
      row.append(...nodes);
    });
    if (pinnedPkg) positionColumnCursor(pinnedPkg, pinnedArch);
  }

  function applyIssueFilter(kind) {
    activeKind = VALID_ISSUE_FILTERS.includes(kind) ? kind : "all";
    filterBtns.forEach((b) => {
      b.classList.toggle("active", b.dataset.statusFilter === activeKind);
    });
  }

  filterBtns.forEach((btn) => {
    btn.addEventListener("click", (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      applyIssueFilter(btn.dataset.statusFilter);
      applyFilters();
      saveStoredState();
    });
  });

  sortToggle.addEventListener("click", () => {
    const mode = sortToggle.dataset.mode === "issues" ? "alpha" : "issues";
    applySort(mode);
    saveStoredState();
  });

  // Restore persisted UI toggles, resetting corrupted storage safely.
  try {
    const saved = loadStoredState();
    if (saved) {
      Object.entries(saved.archKinds).forEach(([arch, kinds]) => {
        const ctrl = archControllers.get(arch);
        if (!ctrl) return;
        const kindSet = new Set(kinds);
        VALID_KINDS.forEach((k) => ctrl.setKind(k, kindSet.has(k)));
      });
      syncGlobalButtons();

      Object.entries(saved.openBlocks).forEach(([block, isOpen]) => {
        const el = block === "issues"
          ? issuesBoxEl
          : block === "crosshair"
            ? crosshairBoxEl
            : document.querySelector(`.arch-pane[data-arch="${CSS.escape(block)}"]`);
        if (el) el.open = isOpen;
      });

      applyIssueFilter(saved.issueFilter);
      if (saved.sort !== "issues") {
        applySort(saved.sort);
      }
      applyFilters();
    }
  } catch (_) {
    resetStoredState();
    archControllers.forEach((ctrl) => VALID_KINDS.forEach((k) => ctrl.setKind(k, true)));
    syncGlobalButtons();
    document.querySelectorAll(".arch-pane, .issues-box").forEach((el) => { el.open = true; });
    if (crosshairBoxEl) crosshairBoxEl.open = false;
    applyIssueFilter("all");
    applySort("issues");
    applyFilters();
  } finally {
    window.setTimeout(() => {
      hydrating = false;
    }, 0);
  }

  document.addEventListener("keydown", (ev) => {
    if (ev.key === "/" && document.activeElement !== qInput) {
      ev.preventDefault();
      qInput.focus();
      return;
    }
    if (ev.key === "Escape") {
      ev.preventDefault();
      pinnedPkg = "";
      pinnedArch = "";
      if (qInput.value !== "") {
        qInput.value = "";
        applyFilters();
      }
      if (document.activeElement === qInput) qInput.blur();
      inspectPkg("", false);
      return;
    }
  });
})();
