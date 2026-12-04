const $ = (id) => document.getElementById(id);

let appState = null;
let presets = [];
let aliases = { default: "", agents: {} };
let activeFetchJob = null;
let activePushJob = null;
let agentLogSource = null;
let agentRawMode = false;
let agentTargets = [];
let agentTimer = null;

async function api(path, opts = {}) {
  const res = await fetch(path, {
    headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
    ...opts,
  });
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : {}; } catch { data = { error: text }; }
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`);
  }
  return data;
}

function setMsg(id, text, isErr = false) {
  const el = $(id);
  if (!el) return;
  el.textContent = text || "";
  el.className = isErr ? "small error-text" : "small ok-text";
}

function applyLocalVisibility() {
  const showLocal = appState?.localClient && appState?.platform === "windows";
  document.querySelectorAll(".local-only").forEach((el) => {
    el.classList.toggle("hidden", !showLocal);
  });
}

async function init() {
  appState = await api("/api/state");
  $("runtime-badge").textContent = appState.webMode ? "Web 模式" : "桌面模式";
  $("logout-btn").classList.toggle("hidden", !appState.authRequired || !appState.authenticated);
  applyLocalVisibility();

  if (appState.authRequired && !appState.authenticated) {
    $("login-overlay").classList.remove("hidden");
    return;
  }
  $("login-overlay").classList.add("hidden");

  if (!appState.mode) {
    $("mode-chooser").classList.remove("hidden");
  } else {
    $("mode-chooser").classList.add("hidden");
    await switchMode(appState.mode, false);
  }
}

$("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("login-error").textContent = "";
  try {
    await api("/api/auth/login", { method: "POST", body: JSON.stringify({ token: $("login-token").value }) });
    await init();
  } catch (err) {
    $("login-error").textContent = err.message;
  }
});

$("logout-btn").addEventListener("click", async () => {
  await api("/api/auth/logout", { method: "POST" });
  location.reload();
});

document.querySelectorAll("[data-choose-mode]").forEach((btn) => {
  btn.addEventListener("click", async () => {
    await switchMode(btn.dataset.chooseMode, true);
    $("mode-chooser").classList.add("hidden");
  });
});

document.querySelectorAll(".mode-btn").forEach((btn) => {
  btn.addEventListener("click", () => switchMode(btn.dataset.mode, true));
});

async function switchMode(mode, persist) {
  if (persist) {
    await api("/api/mode", { method: "POST", body: JSON.stringify({ mode }) });
  }
  appState.mode = mode;
  document.querySelectorAll(".mode-btn").forEach((b) => b.classList.toggle("active", b.dataset.mode === mode));
  $("view-dev").classList.toggle("hidden", mode !== "dev");
  $("view-agent").classList.toggle("hidden", mode !== "agent");
  if (mode === "dev") {
    stopAgentPolling();
    await loadDevData();
  } else {
    await loadAgentData();
    startAgentPolling();
  }
}

// Tabs
document.querySelectorAll("[data-dev-tab]").forEach((btn) => {
  btn.addEventListener("click", () => {
    const t = btn.dataset.devTab;
    document.querySelectorAll("[data-dev-tab]").forEach((b) => b.classList.toggle("active", b === btn));
    ["fetch", "push", "settings"].forEach((k) => $(`dev-tab-${k}`).classList.toggle("hidden", k !== t));
  });
});

document.querySelectorAll("[data-agent-tab]").forEach((btn) => {
  btn.addEventListener("click", () => {
    const t = btn.dataset.agentTab;
    document.querySelectorAll("[data-agent-tab]").forEach((b) => b.classList.toggle("active", b === btn));
    ["console", "config", "webinfo"].forEach((k) => $(`agent-tab-${k}`).classList.toggle("hidden", k !== t));
  });
});

// Native pickers
document.querySelectorAll("[data-pick-dir]").forEach((btn) => {
  btn.addEventListener("click", async () => {
    const targetId = btn.dataset.pickDir;
    try {
      const res = await api("/api/local/pick-dir", { method: "POST", body: JSON.stringify({ title: "选择目录" }) });
      if (res.path) $(targetId).value = res.path;
    } catch (err) { alert(err.message); }
  });
});

document.querySelectorAll("[data-pick-file]").forEach((btn) => {
  btn.addEventListener("click", async () => {
    const targetId = btn.dataset.pickFile;
    try {
      const res = await api("/api/local/pick-file", { method: "POST", body: JSON.stringify({ title: "选择发布包 (.zip)" }) });
      if (res.path) $(targetId).value = res.path;
    } catch (err) { alert(err.message); }
  });
});

// --- DEV MODE ---
async function loadDevData() {
  const [cfg, al, pr] = await Promise.all([
    api("/api/dev/config"),
    api("/api/dev/aliases"),
    api("/api/dev/presets"),
  ]);
  $("dev-server").value = cfg.server || "";
  $("dev-default-out").value = cfg.defaultOut || "./remote-logs";
  if (!$("fetch-out").value) $("fetch-out").value = cfg.defaultOut || "./remote-logs";
  $("dev-token-status").textContent = cfg.hasToken ? `(已保存: ${cfg.tokenPreview})` : "(未配置)";

  aliases = al || { default: "", agents: {} };
  renderAliases();
  presets = pr || [];
  renderPresets();
}

function renderAliases() {
  const dl = $("agent-alias-datalist");
  dl.innerHTML = "";
  const tbody = $("alias-table").querySelector("tbody");
  tbody.innerHTML = "";

  const entries = Object.entries(aliases.agents || {});
  entries.forEach(([alias, id]) => {
    const opt = document.createElement("option");
    opt.value = alias;
    opt.label = `${alias} (${id})`;
    dl.appendChild(opt);

    const tr = document.createElement("tr");
    tr.innerHTML = `
      <td><input type="radio" name="alias-default" ${aliases.default === alias ? "checked" : ""} /></td>
      <td><input class="al-key" value="${escapeAttr(alias)}" /></td>
      <td><input class="al-val" value="${escapeAttr(id)}" /></td>
      <td class="inline-actions">
        <button type="button" class="btn small al-ping">Ping</button>
        <button type="button" class="btn small danger al-del">删</button>
      </td>
    `;
    tr.querySelector(".al-del").addEventListener("click", () => tr.remove());
    tr.querySelector(".al-ping").addEventListener("click", () => runPing(tr.querySelector(".al-val").value.trim() || tr.querySelector(".al-key").value.trim()));
    tbody.appendChild(tr);
  });
}

$("alias-add-btn").addEventListener("click", () => {
  const tbody = $("alias-table").querySelector("tbody");
  const tr = document.createElement("tr");
  tr.innerHTML = `
    <td><input type="radio" name="alias-default" /></td>
    <td><input class="al-key" placeholder="例如 test-pc" /></td>
    <td><input class="al-val" placeholder="例如 win01" /></td>
    <td class="inline-actions">
      <button type="button" class="btn small al-ping">Ping</button>
      <button type="button" class="btn small danger al-del">删</button>
    </td>
  `;
  tr.querySelector(".al-del").addEventListener("click", () => tr.remove());
  tr.querySelector(".al-ping").addEventListener("click", () => runPing(tr.querySelector(".al-val").value.trim()));
  tbody.appendChild(tr);
});

$("alias-save-btn").addEventListener("click", async () => {
  const next = { default: "", agents: {} };
  $("alias-table").querySelectorAll("tbody tr").forEach((tr) => {
    const k = tr.querySelector(".al-key").value.trim();
    const v = tr.querySelector(".al-val").value.trim();
    if (k && v) {
      next.agents[k] = v;
      if (tr.querySelector('input[type="radio"]').checked) next.default = k;
    }
  });
  try {
    aliases = await api("/api/dev/aliases", { method: "PUT", body: JSON.stringify(next) });
    renderAliases();
    setMsg("dev-config-msg", "别名已保存");
  } catch (err) {
    setMsg("dev-config-msg", err.message, true);
  }
});

async function runPing(agent) {
  $("ping-log").textContent = `正在 Ping ${agent || "(默认 Agent)"}...\n`;
  try {
    const job = await api("/api/dev/ping", { method: "POST", body: JSON.stringify({ agent }) });
    streamJob(job.id, $("ping-log"), null, null, null);
  } catch (err) {
    $("ping-log").textContent += `错误: ${err.message}\n`;
  }
}

$("dev-config-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    const saved = await api("/api/dev/config", {
      method: "PUT",
      body: JSON.stringify({
        server: $("dev-server").value.trim(),
        token: $("dev-token").value.trim(),
        defaultOut: $("dev-default-out").value.trim(),
      }),
    });
    $("dev-token").value = "";
    $("dev-token-status").textContent = saved.hasToken ? `(已保存: ${saved.tokenPreview})` : "(未配置)";
    setMsg("dev-config-msg", "连接配置已保存");
  } catch (err) {
    setMsg("dev-config-msg", err.message, true);
  }
});

$("dev-test-relay-btn").addEventListener("click", async () => {
  setMsg("dev-config-msg", "正在测试连通性...");
  try {
    await api("/api/dev/test-relay", { method: "POST", body: JSON.stringify({ server: $("dev-server").value.trim() }) });
    setMsg("dev-config-msg", "Relay /healthz 连接正常");
  } catch (err) {
    setMsg("dev-config-msg", "连接失败: " + err.message, true);
  }
});

// Presets
function renderPresets() {
  const sel = $("preset-select");
  sel.innerHTML = `<option value="">-- 选择预设 --</option>`;
  presets.forEach((p, idx) => {
    const opt = document.createElement("option");
    opt.value = String(idx);
    opt.textContent = p.name;
    sel.appendChild(opt);
  });
}

$("preset-select").addEventListener("change", () => {
  const idx = $("preset-select").value;
  if (idx === "") return;
  const p = presets[Number(idx)];
  if (!p) return;
  $("fetch-agent").value = p.agent || "";
  $("fetch-paths").value = (p.paths || []).join("\n");
  $("fetch-since").value = p.since || "";
  $("fetch-include").value = (p.include || []).join(",");
  $("fetch-out").value = p.out || "";
  $("fetch-sync").checked = !!p.sync;
  $("fetch-no-extract").checked = !!p.noExtract;
  syncExtractMutuallyExclusive();
});

$("preset-save-btn").addEventListener("click", async () => {
  const name = prompt("输入预设名称：");
  if (!name || !name.trim()) return;
  const next = presets.filter((p) => p.name !== name.trim());
  next.push({
    name: name.trim(),
    agent: $("fetch-agent").value.trim(),
    paths: splitLines($("fetch-paths").value),
    since: $("fetch-since").value.trim(),
    include: splitCSV($("fetch-include").value),
    out: $("fetch-out").value.trim(),
    sync: $("fetch-sync").checked,
    noExtract: $("fetch-no-extract").checked,
  });
  presets = await api("/api/dev/presets", { method: "PUT", body: JSON.stringify(next) });
  renderPresets();
});

$("preset-del-btn").addEventListener("click", async () => {
  const idx = $("preset-select").value;
  if (idx === "") return;
  const next = presets.filter((_, i) => i !== Number(idx));
  presets = await api("/api/dev/presets", { method: "PUT", body: JSON.stringify(next) });
  renderPresets();
});

function syncExtractMutuallyExclusive() {
  if ($("fetch-sync").checked) {
    $("fetch-no-extract").checked = false;
    $("fetch-no-extract").disabled = true;
  } else {
    $("fetch-no-extract").disabled = false;
  }
}
$("fetch-sync").addEventListener("change", syncExtractMutuallyExclusive);

$("fetch-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("fetch-log").textContent = "";
  $("fetch-open-dir-btn").classList.add("hidden");
  try {
    const job = await api("/api/dev/fetch", {
      method: "POST",
      body: JSON.stringify({
        agent: $("fetch-agent").value.trim(),
        paths: splitLines($("fetch-paths").value),
        since: $("fetch-since").value.trim(),
        include: splitCSV($("fetch-include").value),
        out: $("fetch-out").value.trim(),
        sync: $("fetch-sync").checked,
        noExtract: $("fetch-no-extract").checked,
      }),
    });
    activeFetchJob = job.id;
    $("fetch-cancel-btn").classList.remove("hidden");
    streamJob(job.id, $("fetch-log"), $("fetch-job-status"), $("fetch-cancel-btn"), (snap) => {
      if (snap.status === "done" && (snap.outputDir || $("fetch-out").value.trim())) {
        $("fetch-open-dir-btn").dataset.dir = snap.outputDir || $("fetch-out").value.trim();
        if (appState.localClient && appState.platform === "windows") {
          $("fetch-open-dir-btn").classList.remove("hidden");
        }
      }
    });
  } catch (err) {
    $("fetch-log").textContent = "启动失败: " + err.message;
  }
});

$("fetch-cancel-btn").addEventListener("click", async () => {
  if (activeFetchJob) await api(`/api/dev/jobs/${activeFetchJob}/cancel`, { method: "POST" });
});

$("fetch-open-dir-btn").addEventListener("click", async () => {
  const dir = $("fetch-open-dir-btn").dataset.dir;
  if (dir) await api("/api/local/open-dir", { method: "POST", body: JSON.stringify({ path: dir }) });
});

$("push-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("push-log").textContent = "";
  try {
    const job = await api("/api/dev/push", {
      method: "POST",
      body: JSON.stringify({
        agent: $("push-agent").value.trim(),
        target: $("push-target").value.trim(),
        filePath: $("push-file").value.trim(),
      }),
    });
    activePushJob = job.id;
    $("push-cancel-btn").classList.remove("hidden");
    streamJob(job.id, $("push-log"), $("push-job-status"), $("push-cancel-btn"), null);
  } catch (err) {
    $("push-log").textContent = "启动失败: " + err.message;
  }
});

$("push-cancel-btn").addEventListener("click", async () => {
  if (activePushJob) await api(`/api/dev/jobs/${activePushJob}/cancel`, { method: "POST" });
});

function streamJob(jobId, logEl, statusEl, cancelBtn, onDone) {
  if (statusEl) { statusEl.textContent = "运行中"; statusEl.className = "badge run"; }
  const es = new EventSource(`/api/dev/jobs/${jobId}/events`);
  es.addEventListener("snapshot", (e) => {
    const snap = JSON.parse(e.data);
    logEl.textContent = (snap.lines || []).join("\n") + (snap.lines?.length ? "\n" : "");
    logEl.scrollTop = logEl.scrollHeight;
    if (snap.status !== "running") {
      es.close();
      if (cancelBtn) cancelBtn.classList.add("hidden");
      if (statusEl) {
        statusEl.textContent = snap.status === "done" ? "完成" : snap.status === "canceled" ? "已取消" : "失败";
        statusEl.className = snap.status === "done" ? "badge ok" : "badge err";
      }
      if (onDone) onDone(snap);
    }
  });
  es.addEventListener("line", (e) => {
    const ev = JSON.parse(e.data);
    logEl.textContent += ev.line + "\n";
    logEl.scrollTop = logEl.scrollHeight;
  });
}

// --- AGENT MODE ---
async function loadAgentData() {
  const [st, cfgView] = await Promise.all([
    api("/api/agent/status"),
    api("/api/agent/config"),
  ]);
  renderAgentStatus(st);
  renderAgentConfig(cfgView);
  connectAgentLogs();

  $("webinfo-listen").textContent = appState.listenAddr || "-";
  $("webinfo-mode").textContent = appState.webMode ? "Web 模式 (--web)" : "桌面窗口模式";
  $("webinfo-auth").textContent = appState.authRequired ? "已启用 Access Token 登录保护" : "本机免登录 (127.0.0.1)";
}

function renderAgentStatus(st) {
  $("st-cfg-path").textContent = st.configPath || "-";
  $("st-cfg-valid").textContent = st.configValid ? "有效" : (st.configError || "未配置或无效");
  $("st-cfg-valid").className = st.configValid ? "ok-text" : "error-text";
  $("st-fg-state").textContent = st.foregroundRunning ? "运行中" : "已停止";
  $("st-fg-state").className = st.foregroundRunning ? "ok-text" : "";

  const svc = st.service || {};
  const svcText = !svc.supported ? "当前系统不支持" : !svc.installed ? "未安装" : svc.state;
  $("st-svc-state").textContent = svcText;
  $("agent-autostart-chk").checked = !!st.autostart;
  $("elevate-banner").classList.toggle("hidden", !svc.supported || !!st.elevated || !appState.localClient);
}

function startAgentPolling() {
  stopAgentPolling();
  agentTimer = setInterval(async () => {
    try {
      const st = await api("/api/agent/status");
      renderAgentStatus(st);
    } catch {}
  }, 4000);
}
function stopAgentPolling() {
  if (agentTimer) { clearInterval(agentTimer); agentTimer = null; }
  if (agentLogSource) { agentLogSource.close(); agentLogSource = null; }
}

function connectAgentLogs() {
  if (agentLogSource) agentLogSource.close();
  agentLogSource = new EventSource("/api/agent/logs/stream");
  agentLogSource.addEventListener("init", (e) => {
    const list = JSON.parse(e.data) || [];
    $("agent-log").textContent = list.map(formatLogEntry).join("\n") + (list.length ? "\n" : "");
    $("agent-log").scrollTop = $("agent-log").scrollHeight;
  });
  agentLogSource.addEventListener("log", (e) => {
    const item = JSON.parse(e.data);
    $("agent-log").textContent += formatLogEntry(item) + "\n";
    $("agent-log").scrollTop = $("agent-log").scrollHeight;
  });
}

function formatLogEntry(item) {
  return item.time ? `[${item.time}] ${item.message}` : item.message;
}

$("agent-clear-log-btn").addEventListener("click", () => { $("agent-log").textContent = ""; });

$("agent-start-btn").addEventListener("click", async () => {
  try {
    const st = await api("/api/agent/start", { method: "POST" });
    renderAgentStatus(st);
    setMsg("agent-ctrl-msg", "前台 Agent 已启动");
  } catch (err) { setMsg("agent-ctrl-msg", err.message, true); }
});

$("agent-stop-btn").addEventListener("click", async () => {
  try {
    const st = await api("/api/agent/stop", { method: "POST" });
    renderAgentStatus(st);
    setMsg("agent-ctrl-msg", "前台 Agent 已停止");
  } catch (err) { setMsg("agent-ctrl-msg", err.message, true); }
});

document.querySelectorAll("[data-svc-action]").forEach((btn) => {
  btn.addEventListener("click", async () => {
    const act = btn.dataset.svcAction;
    try {
      const st = await api(`/api/agent/service/${act}`, { method: "POST" });
      renderAgentStatus(st);
      setMsg("agent-ctrl-msg", `服务操作 (${act}) 完成`);
    } catch (err) { setMsg("agent-ctrl-msg", err.message, true); }
  });
});

$("agent-autostart-chk").addEventListener("change", async () => {
  try {
    await api("/api/agent/autostart", { method: "PUT", body: JSON.stringify({ enabled: $("agent-autostart-chk").checked }) });
    setMsg("agent-ctrl-msg", "开机自启设置已更新");
  } catch (err) {
    $("agent-autostart-chk").checked = !$("agent-autostart-chk").checked;
    setMsg("agent-ctrl-msg", err.message, true);
  }
});

$("elevate-btn").addEventListener("click", async () => {
  try {
    await api("/api/system/elevate", { method: "POST" });
  } catch (err) { alert(err.message); }
});

// Agent Config
function renderAgentConfig(view) {
  const c = view.config || {};
  $("ac-server").value = c.server || "";
  $("ac-agent-id").value = c.agentId || "";
  $("ac-token").value = "";
  $("ac-token-hint").textContent = c.hasToken ? `(已配置: ${c.tokenPreview})` : "(未配置)";
  $("ac-poll").value = c.pollInterval || "5s";
  $("ac-workdir").value = c.workDir || "";
  $("ac-logdir").value = c.logDir || "";
  $("ac-max-file").value = c.maxFileMb || 200;
  $("ac-max-upload").value = c.maxUploadMb || 500;
  $("ac-max-total").value = c.maxTotalMb || 2000;
  $("ac-allow-paths").value = (c.allowPaths || []).join("\n");
  $("ac-raw-yaml").value = view.rawYaml || "";
  agentTargets = c.deployTargets || [];
  renderDeployTargets();

  if (view.validationError) {
    setMsg("agent-cfg-validation", "校验提示: " + view.validationError, true);
  } else if (view.exists) {
    setMsg("agent-cfg-validation", "配置有效: " + view.path);
  } else {
    setMsg("agent-cfg-validation", "配置文件尚未创建，保存后将生成: " + view.path);
  }
}

function renderDeployTargets() {
  const list = $("ac-targets-list");
  list.innerHTML = "";
  agentTargets.forEach((t, idx) => {
    const div = document.createElement("div");
    div.className = "target-card form-stack";
    div.innerHTML = `
      <div class="card-header">
        <strong>目标 #${idx + 1}</strong>
        <button type="button" class="btn small danger t-del">移除</button>
      </div>
      <div class="grid-2-tight">
        <div class="field"><label>名称 (name)</label><input class="t-name" value="${escapeAttr(t.name)}" placeholder="convert-app" /></div>
        <div class="field"><label>部署目录 (dir)</label><input class="t-dir" value="${escapeAttr(t.dir)}" placeholder="D:\\convert\\app" /></div>
      </div>
      <div class="grid-3-tight">
        <div class="field"><label>Windows 服务名 (可选)</label><input class="t-svc" value="${escapeAttr(t.serviceName)}" /></div>
        <div class="field"><label>前台进程名 (可选)</label><input class="t-proc" value="${escapeAttr(t.processName)}" /></div>
        <div class="field"><label>启动计划任务 (可选)</label><input class="t-task" value="${escapeAttr(t.startTask)}" /></div>
      </div>
      <div class="grid-2-tight">
        <div class="field"><label>保留文件规则 (preserve，逗号分隔)</label><input class="t-preserve" value="${escapeAttr((t.preserve || []).join(","))}" placeholder="*.config,appsettings.*.json" /></div>
        <div class="field"><label>超时 (timeout)</label><input class="t-timeout" value="${escapeAttr(t.timeout || "2m")}" /></div>
      </div>
    `;
    div.querySelector(".t-del").addEventListener("click", () => {
      agentTargets.splice(idx, 1);
      renderDeployTargets();
    });
    list.appendChild(div);
  });
}

$("ac-add-target-btn").addEventListener("click", () => {
  agentTargets.push({ name: "", dir: "", serviceName: "", processName: "", startTask: "", preserve: [], timeout: "2m" });
  renderDeployTargets();
});

$("ac-add-allow-path-btn").addEventListener("click", async () => {
  try {
    const res = await api("/api/local/pick-dir", { method: "POST", body: JSON.stringify({ title: "添加允许采集目录" }) });
    if (res.path) {
      const cur = splitLines($("ac-allow-paths").value);
      if (!cur.includes(res.path)) cur.push(res.path);
      $("ac-allow-paths").value = cur.join("\n");
    }
  } catch (err) { alert(err.message); }
});

$("agent-raw-toggle-btn").addEventListener("click", () => {
  agentRawMode = !agentRawMode;
  $("agent-cfg-form").classList.toggle("hidden", agentRawMode);
  $("agent-raw-editor").classList.toggle("hidden", !agentRawMode);
});

$("agent-cfg-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const targets = [];
  $("ac-targets-list").querySelectorAll(".target-card").forEach((card) => {
    const name = card.querySelector(".t-name").value.trim();
    if (!name) return;
    targets.push({
      name,
      dir: card.querySelector(".t-dir").value.trim(),
      serviceName: card.querySelector(".t-svc").value.trim(),
      processName: card.querySelector(".t-proc").value.trim(),
      startTask: card.querySelector(".t-task").value.trim(),
      preserve: splitCSV(card.querySelector(".t-preserve").value),
      timeout: card.querySelector(".t-timeout").value.trim() || "2m",
    });
  });
  try {
    const view = await api("/api/agent/config", {
      method: "PUT",
      body: JSON.stringify({
        server: $("ac-server").value.trim(),
        token: $("ac-token").value.trim(),
        agentId: $("ac-agent-id").value.trim(),
        pollInterval: $("ac-poll").value.trim() || "5s",
        workDir: $("ac-workdir").value.trim(),
        logDir: $("ac-logdir").value.trim(),
        maxFileMb: Number($("ac-max-file").value) || 200,
        maxUploadMb: Number($("ac-max-upload").value) || 500,
        maxTotalMb: Number($("ac-max-total").value) || 2000,
        allowPaths: splitLines($("ac-allow-paths").value),
        deployTargets: targets,
      }),
    });
    renderAgentConfig(view);
    setMsg("agent-cfg-validation", "配置校验通过并已保存（如 Agent 正在运行请重启以生效）");
  } catch (err) {
    setMsg("agent-cfg-validation", "保存失败: " + err.message, true);
  }
});

$("agent-save-raw-btn").addEventListener("click", async () => {
  try {
    const view = await api("/api/agent/config/raw", {
      method: "PUT",
      body: JSON.stringify({ rawYaml: $("ac-raw-yaml").value }),
    });
    renderAgentConfig(view);
    setMsg("agent-cfg-validation", "YAML 校验通过并已保存");
  } catch (err) {
    setMsg("agent-cfg-validation", "保存失败: " + err.message, true);
  }
});

$("agent-test-relay-btn").addEventListener("click", async () => {
  setMsg("agent-cfg-validation", "正在测试 Relay 连通性...");
  try {
    await api("/api/agent/test-relay", { method: "POST", body: JSON.stringify({ server: $("ac-server").value.trim() }) });
    setMsg("agent-cfg-validation", "Relay /healthz 连接正常");
  } catch (err) {
    setMsg("agent-cfg-validation", "连接失败: " + err.message, true);
  }
});

function splitLines(v) {
  return (v || "").split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
}
function splitCSV(v) {
  return (v || "").split(",").map((s) => s.trim()).filter(Boolean);
}
function escapeAttr(v) {
  return String(v || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
}

init();
