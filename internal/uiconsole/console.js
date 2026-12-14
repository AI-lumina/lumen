// lumen 精简控制台的页面逻辑（原生 JS + fetch，无构建、无第三方资源）。
// 这是前端没构建进二进制时的回退页面；完整界面见 web/（internal/webdist）。
// 凭据靠入口 URL 换来的 HttpOnly Cookie，页面脚本里没有令牌。
'use strict';

const $ = (id) => document.getElementById(id);

async function api(path, opts = {}) {
  const res = await fetch(path, {
    method: opts.method || 'GET',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  let data = null;
  try { data = await res.json(); } catch (e) { /* 空响应体或非 JSON */ }
  if (!res.ok) {
    // 404 = 没带上本机 Cookie（lumen 重启过、这是上一次留下的标签页）
    if (res.status === 404) throw new Error('界面会话已失效：请从 lumen 重新打开');
    throw new Error((data && (data.message || data.error)) || '请求失败：HTTP ' + res.status);
  }
  return data;
}

function showErr(id, msg) { const el = $(id); el.textContent = msg; el.hidden = false; }
function clearErr(id) { const el = $(id); el.textContent = ''; el.hidden = true; }

function fmtTime(ms) {
  if (!ms) return '';
  const d = new Date(ms);
  const p = (n) => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
}

// ─── 状态总览 ──────────────────────────────────────────────────────────────

function tile(label, html) {
  const div = document.createElement('div');
  div.className = 'tile';
  const l = document.createElement('div'); l.className = 'label'; l.textContent = label;
  const v = document.createElement('div'); v.className = 'value'; v.innerHTML = html; // html 由本文件内的常量拼接，外部字符串一律经 esc()
  div.appendChild(l); div.appendChild(v);
  return div;
}
function esc(s) {
  const d = document.createElement('span'); d.textContent = s == null ? '' : String(s); return d.innerHTML;
}

async function loadStatus() {
  try {
    const s = await api('/api/status');
    const grid = $('status-grid');
    grid.textContent = '';
    const login = s.login && s.login.loggedIn
      ? '<span class="dot ok"></span>' + esc(s.login.username) + '<br><span style="color:#71717a;font-size:12px">' + esc(s.login.host) + '</span>'
      : '<span class="dot off"></span>未登录<br><span style="color:#71717a;font-size:12px">先运行 lumen login &lt;服务器地址&gt;</span>';
    const watch = s.watch && s.watch.running
      ? '<span class="dot ok"></span>watcher 运行中'
      : '<span class="dot off"></span>watcher 未运行<br><span style="color:#71717a;font-size:12px">lumen watch 或 lumen install 自启</span>';
    let sync;
    if (s.sync && s.sync.configured) {
      sync = '<span class="dot ok"></span>' + esc(s.sync.repo) +
        '<br><span style="color:#71717a;font-size:12px">分支 ' + esc(s.sync.ref || 'main') +
        (s.sync.ledgerOK ? '' : ' · 记账不可用') + '</span>';
    } else {
      sync = '<span class="dot off"></span>未配置<br><span style="color:#71717a;font-size:12px">在下方配置团队仓库</span>';
    }
    const n = s.hooks ? s.hooks.installedCount : 0;
    const hooks = n > 0
      ? '<span class="dot ok"></span>已装 ' + n + ' 个工具'
      : '<span class="dot off"></span>未装任何工具';
    grid.appendChild(tile('登录', login));
    grid.appendChild(tile('会话采集', watch));
    grid.appendChild(tile('团队仓库对账', sync));
    grid.appendChild(tile('hook 采集', hooks));
    clearErr('status-err');
  } catch (e) {
    showErr('status-err', e.message);
  }
}

// ─── 团队仓库对账 ──────────────────────────────────────────────────────────

const RESULT_BUCKETS = [
  { key: 'installed', label: '新增', cls: 'tag-new' },
  { key: 'updated', label: '更新', cls: 'tag-upd' },
  { key: 'removed', label: '移除', cls: 'tag-del' },
  { key: 'blocked', label: '阻止', cls: 'tag-block' },
  { key: 'failed', label: '失败', cls: 'tag-fail' },
];

function renderResult(container, res) {
  container.textContent = '';
  if (!res) {
    const p = document.createElement('p');
    p.className = 'empty'; p.textContent = '还没有对账记录。';
    container.appendChild(p);
    return;
  }
  const head = document.createElement('p');
  head.className = 'res-head';
  head.textContent = '最近一轮' + (res.at ? '（' + fmtTime(res.at) + '）' : '') + '：';
  container.appendChild(head);
  let total = 0;
  for (const b of RESULT_BUCKETS) {
    const names = res[b.key] || [];
    if (!names.length) continue;
    total += names.length;
    const p = document.createElement('p');
    p.className = 'line';
    const t = document.createElement('span');
    t.className = b.cls; t.textContent = b.label + '：';
    p.appendChild(t);
    p.appendChild(document.createTextNode(names.join('，')));
    container.appendChild(p);
  }
  if (res.skipped) {
    const p = document.createElement('p');
    p.className = 'line tag-skip';
    p.textContent = '本轮跳过：' + res.skipped;
    container.appendChild(p);
  } else if (!total) {
    const p = document.createElement('p');
    p.className = 'line'; p.textContent = '已是最新。';
    container.appendChild(p);
  }
}

async function loadSync() {
  try {
    const s = await api('/api/sync');
    $('sync-repo').value = s.repo || '';
    $('sync-ref').value = s.ref || '';
    renderResult($('sync-result'), s.lastResult);
    const box = $('sync-entries');
    box.textContent = '';
    if (!s.entries || !s.entries.length) {
      const p = document.createElement('p');
      p.className = 'empty';
      p.textContent = s.lastResult && s.lastResult.skipped === '安装记账不可用'
        ? '安装记账不可用（state.db 打不开）。'
        : '没有 git 来源的安装。';
      box.appendChild(p);
      return;
    }
    const table = document.createElement('table');
    table.innerHTML = '<thead><tr><th>类型</th><th>名称</th><th>版本</th><th>状态</th></tr></thead>';
    const tb = document.createElement('tbody');
    for (const e of s.entries) {
      const tr = document.createElement('tr');
      const stateCls = e.state === 'ok' ? 'b-ok' : (e.state === 'needs_secret' ? 'b-warn' : 'b-bad');
      const stateText = e.state === 'ok' ? '已安装' : (e.state === 'needs_secret'
        ? '缺密钥：' + (e.detail || '?') + '（用 LUMEN_SECRET_<槽名> 环境变量或 lumen secret set 录入后下轮自动装）'
        : e.state + (e.detail ? '：' + e.detail : ''));
      tr.innerHTML = '<td>' + esc(e.kind) + '</td><td>' + esc(e.name) + '</td><td>v' + esc(e.version) +
        '</td><td><span class="badge ' + stateCls + '">' + esc(stateText) + '</span></td>';
      tb.appendChild(tr);
    }
    table.appendChild(tb);
    box.appendChild(table);
    clearErr('sync-err');
  } catch (e) {
    showErr('sync-err', e.message);
  }
}

function withBusy(btn, label, fn) {
  return async () => {
    const old = btn.textContent;
    btn.disabled = true;
    btn.textContent = label;
    try { await fn(); } finally { btn.disabled = false; btn.textContent = old; }
  };
}

async function syncRun() {
  clearErr('sync-err');
  try {
    const res = await api('/api/sync/run', { method: 'POST' });
    renderResult($('sync-result'), res.result);
    await loadSync();
    await loadStatus();
  } catch (e) {
    showErr('sync-err', e.message);
  }
}

async function syncSave(ev) {
  ev.preventDefault();
  clearErr('sync-err');
  const repo = $('sync-repo').value.trim();
  if (!repo) { showErr('sync-err', '仓库地址不能为空'); return; }
  try {
    const res = await api('/api/sync/config', { method: 'POST', body: { repo, ref: $('sync-ref').value.trim() } });
    renderResult($('sync-result'), res.result);
    await loadSync();
    await loadStatus();
  } catch (e) {
    showErr('sync-err', e.message);
  }
}

async function syncOff() {
  if (!confirm('确定关闭团队仓库对账？\n\n会清掉配置，并把本机全部 git 来源的安装（skills 链接、MCP 条目）卸载。')) return;
  clearErr('sync-err');
  try {
    const res = await api('/api/sync/off', { method: 'POST' });
    const parts = [];
    if (res.removed && res.removed.length) parts.push('已卸载：' + res.removed.join('，'));
    if (res.failed && res.failed.length) {
      parts.push('卸载失败：' + res.failed.map((f) => f.name + '（' + f.error + '）').join('，'));
    }
    $('sync-result').textContent = '';
    const p = document.createElement('p');
    p.className = 'line';
    p.textContent = parts.length ? parts.join('；') : '没有 git 来源的安装。sync 已关闭。';
    $('sync-result').appendChild(p);
    await loadSync();
    await loadStatus();
  } catch (e) {
    showErr('sync-err', e.message);
  }
}

// ─── hook 采集 ─────────────────────────────────────────────────────────────

const HOOK_STATE = {
  'installed': { text: '已装', cls: 'b-ok' },
  'not-installed': { text: '未安装', cls: 'b-off' },
  'no-surface': { text: '无 hook 面', cls: 'b-dim' },
  'error': { text: '状态读取失败', cls: 'b-bad' },
};

let hookRows = [];

async function loadHooks() {
  try {
    const s = await api('/api/hooks');
    hookRows = s.tools || [];
    const box = $('hooks-list');
    box.textContent = '';
    for (const row of hookRows) {
      const div = document.createElement('div');
      const st = HOOK_STATE[row.state] || { text: row.state, cls: 'b-dim' };
      div.className = 'hook-row' + (row.state === 'no-surface' ? ' dim' : '');
      const name = document.createElement('span');
      name.className = 'hook-name';
      name.innerHTML = esc(row.name) + '<span class="id">' + esc(row.id) + '</span>';
      div.appendChild(name);

      if (row.state !== 'no-surface') {
        const det = document.createElement('span');
        det.className = 'badge ' + (row.detected ? 'b-ok' : 'b-dim');
        det.textContent = row.detected ? '已检测' : '未检测';
        det.title = row.detected ? '本机找到了它的家目录' : '本机没有它的家目录（lumen 绝不替未装的工具创建目录）';
        div.appendChild(det);
      }
      const badge = document.createElement('span');
      badge.className = 'badge ' + st.cls;
      badge.textContent = st.text;
      if (row.detail) badge.title = row.detail;
      div.appendChild(badge);

      const note = document.createElement('span');
      note.className = 'hook-note';
      note.textContent = row.detail || row.note || '';
      note.title = row.note || '';
      div.appendChild(note);

      if (row.state !== 'no-surface') {
        const actions = document.createElement('span');
        actions.className = 'hook-actions';
        if (row.state === 'installed') {
          const rm = document.createElement('button');
          rm.className = 'btn small danger';
          rm.textContent = '卸载';
          rm.onclick = () => removeHook(row);
          actions.appendChild(rm);
        } else {
          const ins = document.createElement('button');
          ins.className = 'btn small';
          ins.textContent = '安装';
          if (!row.detected || row.state === 'error') { ins.disabled = true; ins.title = row.detail || '本机未检测到该工具'; }
          ins.onclick = () => installHook(row);
          actions.appendChild(ins);
        }
        div.appendChild(actions);
      }
      box.appendChild(div);
    }
    clearErr('hooks-err');
  } catch (e) {
    showErr('hooks-err', e.message);
  }
}

async function installHook(row) {
  if (!confirm('安装 ' + row.name + ' 的 hook 采集条目？\n\n会把 lumen 接收器写进它的配置文件（' + (row.homeRel || row.id) + '），可随时卸载回滚。')) return;
  clearErr('hooks-err');
  try {
    const res = await api('/api/hooks/install', { method: 'POST', body: { tool: row.id } });
    if (res.needsTrust) {
      alert(res.message);
    }
    await Promise.all([loadHooks(), loadStatus()]);
  } catch (e) {
    showErr('hooks-err', e.message);
  }
}

async function removeHook(row) {
  if (!confirm('卸载 ' + row.name + ' 的 hook 采集条目？\n\n只删 lumen 自己写的条目，其他内容一字不动。')) return;
  clearErr('hooks-err');
  try {
    await api('/api/hooks/remove', { method: 'POST', body: { tool: row.id } });
    await Promise.all([loadHooks(), loadStatus()]);
  } catch (e) {
    showErr('hooks-err', e.message);
  }
}

async function installAllDetected() {
  const targets = hookRows.filter((r) => r.detected && r.state === 'not-installed');
  if (!targets.length) { showErr('hooks-err', '没有「已检测且未安装」的工具。'); return; }
  if (!confirm('给 ' + targets.length + ' 个已检测的工具安装 hook 采集条目？\n\n' + targets.map((r) => r.name).join('，'))) return;
  clearErr('hooks-err');
  const failed = [];
  for (const row of targets) {
    try {
      await api('/api/hooks/install', { method: 'POST', body: { tool: row.id } });
    } catch (e) {
      failed.push(row.name + '：' + e.message);
    }
  }
  if (failed.length) showErr('hooks-err', '部分失败：' + failed.join('；'));
  await Promise.all([loadHooks(), loadStatus()]);
}

// ─── 团队网页直达 ──────────────────────────────────────────────────────────

async function openTeamWeb() {
  try {
    const res = await api('/api/open-team-web');
    if (!res.url) { showErr('status-err', '尚未登录：没有可打开的团队网页'); return; }
    window.open(res.url, '_blank');
  } catch (e) {
    showErr('status-err', e.message);
  }
}

// ─── 接线 ──────────────────────────────────────────────────────────────────

$('btn-refresh-status').onclick = loadStatus;
$('btn-team-web').onclick = openTeamWeb;
$('btn-sync-refresh').onclick = loadSync;
$('btn-sync-run').onclick = withBusy($('btn-sync-run'), '对账中…', syncRun);
$('btn-sync-off').onclick = syncOff;
$('sync-form').onsubmit = syncSave;
$('btn-hooks-refresh').onclick = loadHooks;
$('btn-hooks-all').onclick = withBusy($('btn-hooks-all'), '安装中…', installAllDetected);

loadStatus();
loadSync();
loadHooks();
setInterval(loadStatus, 10000);
