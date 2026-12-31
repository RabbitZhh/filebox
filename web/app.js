'use strict';

const $ = (id) => document.getElementById(id);

const state = {
  username: '',
  path: '/',
  page: 1,
  pages: 1,
  total: 0,
  sort: 'name',
  order: 'asc',
  view: 'files',
  selected: new Set(),
};

/* ---------- 基础工具 ---------- */

function esc(s) {
  return String(s).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

function fmtSize(n) {
  if (n === null || n === undefined) return '-';
  if (n < 1024) return n + ' B';
  const units = ['KB', 'MB', 'GB', 'TB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return n.toFixed(n >= 100 ? 0 : 1) + ' ' + units[i];
}

function fmtTime(ts) {
  if (!ts) return '-';
  const d = new Date(ts * 1000);
  const p = (x) => String(x).padStart(2, '0');
  return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) +
    ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
}

// 与后端 textExts 保持一致的文本扩展名
const TEXT_EXTS = new Set([
  '.txt', '.log', '.md', '.markdown', '.json', '.csv', '.tsv', '.yml',
  '.yaml', '.xml', '.ini', '.conf', '.cfg', '.env', '.js', '.ts', '.css',
  '.html', '.htm', '.py', '.sh', '.go', '.java', '.c', '.cpp', '.h',
  '.sql', '.gitignore', '.dockerignore',
]);

function isTextFile(name) {
  const i = name.lastIndexOf('.');
  if (i < 0) return false;
  return TEXT_EXTS.has(name.slice(i).toLowerCase());
}

function joinPath(base, name) {
  return base === '/' ? '/' + name : base + '/' + name;
}

let toastTimer = null;
function toast(msg, isError) {
  const el = $('toast');
  el.textContent = msg;
  el.className = 'toast show' + (isError ? ' error' : '');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = 'toast'; }, 2600);
}

async function api(url, opts = {}) {
  const init = Object.assign({}, opts);
  if (init.body !== undefined) {
    init.headers = Object.assign({ 'Content-Type': 'application/json' }, init.headers);
    init.body = JSON.stringify(init.body);
  }
  let res;
  try {
    res = await fetch(url, init);
  } catch (e) {
    throw new Error('网络错误');
  }
  if (res.status === 401) {
    showLogin();
    throw new Error('未登录');
  }
  let data = {};
  try { data = await res.json(); } catch (e) { /* ignore */ }
  if (!res.ok || data.error) {
    throw new Error(data.error || ('请求失败 (' + res.status + ')'));
  }
  return data;
}

/* ---------- 弹窗 ---------- */

function askText(title, value, placeholder) {
  return new Promise((resolve) => {
    const overlay = $('modalOverlay');
    const input = $('modalInput');
    $('modalTitle').textContent = title;
    input.value = value || '';
    input.placeholder = placeholder || '';
    overlay.classList.remove('hidden');
    setTimeout(() => { input.focus(); input.select(); }, 0);
    const done = (v) => {
      overlay.classList.add('hidden');
      $('modalOk').onclick = null;
      $('modalCancel').onclick = null;
      overlay.onclick = null;
      input.onkeydown = null;
      resolve(v);
    };
    $('modalOk').onclick = () => done(input.value.trim());
    $('modalCancel').onclick = () => done(null);
    overlay.onclick = (e) => { if (e.target === overlay) done(null); };
    input.onkeydown = (e) => {
      if (e.key === 'Enter') done(input.value.trim());
      if (e.key === 'Escape') done(null);
    };
  });
}

/* ---------- 视图切换 ---------- */

function showView(name) {
  state.view = name;
  $('fileView').classList.toggle('hidden', name !== 'files');
  $('searchView').classList.toggle('hidden', name !== 'search');
  $('trashView').classList.toggle('hidden', name !== 'trash');
  $('breadcrumb').style.visibility = name === 'files' ? 'visible' : 'hidden';
  $('btnMkdir').classList.toggle('hidden', name !== 'files');
  $('btnUpload').classList.toggle('hidden', name !== 'files');
}

function showLogin() {
  $('loginView').classList.remove('hidden');
  $('appView').classList.add('hidden');
  $('modalOverlay').classList.add('hidden');
}

/* ---------- 登录 ---------- */

async function doLogin() {
  const username = $('loginUser').value.trim();
  const password = $('loginPass').value;
  const errEl = $('loginError');
  errEl.classList.add('hidden');
  if (!username || !password) {
    errEl.textContent = '请输入用户名和密码';
    errEl.classList.remove('hidden');
    return;
  }
  try {
    const me = await api('/api/login', { method: 'POST', body: { username, password } });
    enterApp(me.username);
  } catch (e) {
    errEl.textContent = e.message;
    errEl.classList.remove('hidden');
  }
}

function enterApp(username) {
  state.username = username;
  $('whoami').textContent = username;
  $('loginView').classList.add('hidden');
  $('appView').classList.remove('hidden');
  loadDir('/');
}

/* ---------- 文件列表 ---------- */

async function loadDir(path, page) {
  if (path !== undefined) state.path = path;
  if (page !== undefined) state.page = page;
  showView('files');
  try {
    const q = new URLSearchParams({
      path: state.path,
      page: state.page,
      pageSize: 200,
      sort: state.sort,
      order: state.order,
    });
    const data = await api('/api/list?' + q.toString());
    state.page = data.page;
    state.pages = data.pages;
    state.total = data.total;
    state.selected.clear();
    renderBreadcrumb(data.path);
    renderFileTable(data.entries);
    renderToolbar();
    updateSortIndicators();
  } catch (e) {
    if (e.message !== '未登录') toast(e.message, true);
  }
}

function renderBreadcrumb(path) {
  const nav = $('breadcrumb');
  nav.innerHTML = '';
  const parts = path.split('/').filter(Boolean);
  const mk = (text, target) => {
    const a = document.createElement('a');
    a.textContent = text;
    a.href = '#';
    a.onclick = (e) => { e.preventDefault(); loadDir(target); };
    return a;
  };
  nav.appendChild(mk('首页', '/'));
  let acc = '';
  for (const p of parts) {
    acc += '/' + p;
    const sep = document.createElement('span');
    sep.className = 'crumb-sep';
    sep.textContent = '/';
    nav.appendChild(sep);
    nav.appendChild(mk(p, acc));
  }
}

function renderToolbar() {
  $('pathInfo').textContent = '共 ' + state.total + ' 项';
  $('pageInfo').textContent = '第 ' + state.page + ' / ' + state.pages + ' 页';
  $('prevPage').disabled = state.page <= 1;
  $('nextPage').disabled = state.page >= state.pages;
  updateBulkBar();
}

function renderFileTable(entries) {
  const tbody = $('fileBody');
  tbody.innerHTML = '';
  $('checkAll').checked = false;
  if (!entries.length) {
    tbody.innerHTML = '<tr><td colspan="5" class="empty">此目录为空，可点「上传」或拖拽文件到此页面</td></tr>';
    return;
  }
  for (const e of entries) {
    const rel = joinPath(state.path, e.name);
    const icon = e.isDir ? '📁' : '📄';
    let nameCell;
    if (e.isDir) {
      nameCell = '<button class="name-link" data-open="' + esc(rel) + '">' + icon + ' ' + esc(e.name) + '</button>';
    } else if (isTextFile(e.name)) {
      nameCell = '<button class="name-link" data-edit="' + esc(rel) + '">' + icon + ' ' + esc(e.name) + '</button>';
    } else {
      nameCell = '<a class="name-link" href="/api/download?path=' + encodeURIComponent(rel) + '&download=1">' + icon + ' ' + esc(e.name) + '</a>';
    }
    const dlBtn = e.isDir ? '' : '<button data-dl="' + esc(rel) + '">下载</button>';
    const tr = document.createElement('tr');
    tr.innerHTML =
      '<td class="col-check"><input type="checkbox" data-check="' + esc(rel) + '"></td>' +
      '<td class="col-name">' + nameCell + '</td>' +
      '<td class="col-size">' + (e.isDir ? '-' : fmtSize(e.size)) + '</td>' +
      '<td class="col-mtime">' + fmtTime(e.mtime) + '</td>' +
      '<td class="col-actions">' +
        dlBtn +
        '<button data-rename="' + esc(rel) + '">改名</button>' +
        '<button data-del="' + esc(rel) + '" class="danger">删除</button>' +
      '</td>';
    tbody.appendChild(tr);
  }
}

function updateSortIndicators() {
  document.querySelectorAll('th.sortable').forEach((th) => {
    th.textContent = th.textContent.replace(/ [↑↓]$/, '');
    if (th.dataset.sort === state.sort) {
      th.textContent += state.order === 'asc' ? ' ↑' : ' ↓';
    }
  });
}

function updateBulkBar() {
  const n = state.selected.size;
  $('bulkBar').classList.toggle('hidden', n === 0);
  $('selCount').textContent = '已选 ' + n + ' 项';
}

/* ---------- 文件操作 ---------- */

async function doRename(rel) {
  const to = await askText('改名 / 移动', rel, '输入新路径，如 /文档/新名字.txt');
  if (to === null || to === '' || to === rel) return;
  try {
    await api('/api/rename', { method: 'POST', body: { from: rel, to } });
    toast('完成');
    loadDir();
  } catch (e) { toast(e.message, true); }
}

async function doDelete(paths) {
  if (!paths.length) return;
  if (!confirm('将 ' + paths.length + ' 项移入回收站？')) return;
  try {
    const data = await api('/api/delete', { method: 'POST', body: { paths } });
    const failed = (data.results || []).filter((x) => !x.ok);
    if (failed.length) toast(failed.length + ' 项失败：' + failed[0].error, true);
    else toast('已移入回收站');
    state.selected.clear();
    loadDir();
  } catch (e) { toast(e.message, true); }
}

async function doMkdir() {
  const name = await askText('新建文件夹', '', '文件夹名称');
  if (!name) return;
  const target = state.path === '/' ? '/' + name : state.path + '/' + name;
  try {
    await api('/api/mkdir', { method: 'POST', body: { path: target } });
    toast('已创建');
    loadDir();
  } catch (e) { toast(e.message, true); }
}

/* ---------- 上传(文件/文件夹) ---------- */

// 把 <input type=file> 的文件列表转成 {file, rel} 结构
function listFromFileInput(fileList) {
  const out = [];
  for (const f of fileList) {
    const rel = f.webkitRelativePath || f.name;
    out.push({ file: f, rel: rel });
  }
  return out;
}

// 拖拽: 递归遍历 DataTransferItem, 保留文件夹结构
async function listFromDataTransfer(dt) {
  const out = [];
  const items = dt.items;
  if (!items || !items.length || !items[0].webkitGetAsEntry) {
    for (const f of dt.files) out.push({ file: f, rel: f.name });
    return out;
  }
  const entries = [];
  for (const item of items) {
    const entry = item.webkitGetAsEntry && item.webkitGetAsEntry();
    if (entry) entries.push(entry);
  }
  const walk = (entry, prefix) => new Promise((resolve) => {
    if (entry.isFile) {
      entry.file((file) => {
        out.push({ file: file, rel: prefix + entry.name });
        resolve();
      }, () => resolve());
    } else if (entry.isDirectory) {
      const reader = entry.createReader();
      const readBatch = () => {
        reader.readEntries((batch) => {
          if (!batch.length) { resolve(); return; }
          Promise.all(batch.map((child) => walk(child, prefix + entry.name + '/')))
            .then(readBatch);
        }, () => resolve());
      };
      readBatch();
    } else {
      resolve();
    }
  });
  await Promise.all(entries.map((e) => walk(e, '')));
  return out;
}

function uploadFiles(list) {
  list = (list || []).filter((x) => x && x.file);
  if (!list.length) return;
  const fd = new FormData();
  fd.append('path', state.path);
  for (const item of list) {
    fd.append('files', item.file);
    fd.append('relpaths', item.rel);
  }

  const box = $('uploadProgress');
  const bar = $('uploadBar');
  const text = $('uploadText');
  box.classList.remove('hidden');
  bar.style.width = '0%';
  text.textContent = '上传中... (0/' + list.length + ')';

  const xhr = new XMLHttpRequest();
  xhr.open('POST', '/api/upload');
  xhr.upload.onprogress = (e) => {
    if (e.lengthComputable) {
      const pct = Math.round((e.loaded / e.total) * 100);
      bar.style.width = pct + '%';
      text.textContent = '上传中... ' + pct + '%';
    }
  };
  xhr.onload = () => {
    box.classList.add('hidden');
    let data = {};
    try { data = JSON.parse(xhr.responseText); } catch (e) { /* ignore */ }
    if (xhr.status >= 200 && xhr.status < 300 && data.ok) {
      toast('已上传 ' + (data.saved || []).length + ' 个文件');
      loadDir();
    } else {
      toast(data.error || ('上传失败 (' + xhr.status + ')'), true);
    }
  };
  xhr.onerror = () => {
    box.classList.add('hidden');
    toast('上传失败：网络错误', true);
  };
  xhr.send(fd);
}

/* ---------- 文本编辑器 ---------- */

let editorPath = null;
let editorDirty = false;

async function openEditor(rel) {
  try {
    const data = await api('/api/text?path=' + encodeURIComponent(rel));
    editorPath = rel;
    editorDirty = false;
    $('editorTitle').textContent = rel.slice(rel.lastIndexOf('/') + 1);
    $('editorInfo').textContent = rel;
    $('editorMsg').textContent = '';
    $('editorBody').value = data.content;
    $('editorOverlay').classList.remove('hidden');
    $('editorBody').focus();
  } catch (e) {
    toast(e.message, true);
  }
}

function closeEditor(force) {
  if (!force && editorDirty && !confirm('有未保存的修改，确定关闭吗？')) return;
  $('editorOverlay').classList.add('hidden');
  editorPath = null;
  editorDirty = false;
}

async function saveEditor() {
  if (!editorPath) return;
  const msg = $('editorMsg');
  msg.textContent = '保存中...';
  try {
    await api('/api/text', {
      method: 'POST',
      body: { path: editorPath, content: $('editorBody').value },
    });
    msg.textContent = '';
    editorDirty = false;
    toast('已保存');
    loadDir();
  } catch (e) {
    msg.textContent = e.message;
  }
}

async function doNewText() {
  let name = await askText('新建文本文件', '新建文本文档.txt', '文件名（如 note.txt）');
  if (!name) return;
  if (name.indexOf('.') < 0) name += '.txt';
  const target = joinPath(state.path, name);
  try {
    await api('/api/text', {
      method: 'POST',
      body: { path: target, content: '', create_only: true },
    });
    toast('已创建');
    openEditor(target);
  } catch (e) {
    toast(e.message, true);
  }
}

/* ---------- 搜索 ---------- */

async function doSearch() {
  const q = $('searchInput').value.trim();
  if (!q) return;
  try {
    const data = await api('/api/search?q=' + encodeURIComponent(q));
    renderSearchResults(q, data);
    showView('search');
  } catch (e) { toast(e.message, true); }
}

function renderSearchResults(q, data) {
  let info = '搜索 “' + q + '”：' + data.results.length + ' 条结果 · 扫描 ' +
    data.scanned + ' 项 · ' + data.elapsedMs + 'ms' + (data.indexed ? ' · 索引' : '');
  if (data.truncated) info += ' · 结果或扫描已达上限（可在配置调整）';
  $('searchInfo').textContent = info;

  const tbody = $('searchBody');
  tbody.innerHTML = '';
  if (!data.results.length) {
    tbody.innerHTML = '<tr><td colspan="5" class="empty">没有找到匹配的文件</td></tr>';
    return;
  }
  for (const h of data.results) {
    const parent = h.path.slice(0, h.path.lastIndexOf('/')) || '/';
    const tr = document.createElement('tr');
    tr.innerHTML =
      '<td class="col-name"><a class="name-link" href="/api/download?path=' +
        encodeURIComponent(h.path) + '&download=1">📄 ' + esc(h.name) + '</a></td>' +
      '<td class="col-path"><button class="path-link" data-goto="' + esc(parent) + '">' + esc(parent) + '</button></td>' +
      '<td class="col-size">' + (h.isDir ? '-' : fmtSize(h.size)) + '</td>' +
      '<td class="col-mtime">' + fmtTime(h.mtime) + '</td>' +
      '<td class="col-actions"><button data-del="' + esc(h.path) + '" class="danger">删除</button></td>';
    tbody.appendChild(tr);
  }
}

/* ---------- 回收站 ---------- */

async function loadTrash() {
  try {
    const data = await api('/api/trash');
    renderTrash(data.items || []);
    showView('trash');
  } catch (e) {
    if (e.message !== '未登录') toast(e.message, true);
  }
}

function renderTrash(items) {
  const tbody = $('trashBody');
  tbody.innerHTML = '';
  if (!items.length) {
    tbody.innerHTML = '<tr><td colspan="5" class="empty">回收站是空的</td></tr>';
    return;
  }
  for (const it of items) {
    const tr = document.createElement('tr');
    tr.innerHTML =
      '<td class="col-name">' + (it.isDir ? '📁' : '📄') + ' ' + esc(it.name) + '</td>' +
      '<td class="col-path">' + esc(it.origPath) + '</td>' +
      '<td class="col-size">' + (it.isDir ? '-' : fmtSize(it.size)) + '</td>' +
      '<td class="col-mtime">' + fmtTime(it.deletedAt) + '</td>' +
      '<td class="col-actions">' +
        '<button data-restore="' + esc(it.id) + '">还原</button>' +
        '<button data-purge="' + esc(it.id) + '" class="danger">彻底删除</button>' +
      '</td>';
    tbody.appendChild(tr);
  }
}

/* ---------- 事件绑定 ---------- */

function bindEvents() {
  // 登录
  $('loginBtn').addEventListener('click', doLogin);
  $('loginPass').addEventListener('keydown', (e) => { if (e.key === 'Enter') doLogin(); });
  $('loginUser').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('loginPass').focus(); });
  $('btnLogout').addEventListener('click', async () => {
    try { await api('/api/logout', { method: 'POST', body: {} }); } catch (e) { /* ignore */ }
    showLogin();
  });

  // 顶栏
  $('btnMkdir').addEventListener('click', doMkdir);
  $('btnNewText').addEventListener('click', doNewText);
  $('btnUpload').addEventListener('click', () => $('fileInput').click());
  $('btnUploadDir').addEventListener('click', () => $('dirInput').click());
  $('btnTrash').addEventListener('click', loadTrash);
  $('btnRefresh').addEventListener('click', () => loadDir());
  $('searchBtn').addEventListener('click', doSearch);
  $('searchInput').addEventListener('keydown', (e) => { if (e.key === 'Enter') doSearch(); });

  // 分页
  $('prevPage').addEventListener('click', () => loadDir(undefined, state.page - 1));
  $('nextPage').addEventListener('click', () => loadDir(undefined, state.page + 1));

  // 排序
  document.querySelectorAll('th.sortable').forEach((th) => {
    th.addEventListener('click', () => {
      const f = th.dataset.sort;
      if (state.sort === f) {
        state.order = state.order === 'asc' ? 'desc' : 'asc';
      } else {
        state.sort = f;
        state.order = 'asc';
      }
      loadDir(undefined, 1);
    });
  });

  // 文件表格：打开/编辑/下载/改名/删除
  $('fileBody').addEventListener('click', (ev) => {
    const t = ev.target.closest('button');
    if (!t) return;
    if (t.dataset.open !== undefined) loadDir(t.dataset.open);
    else if (t.dataset.edit !== undefined) openEditor(t.dataset.edit);
    else if (t.dataset.dl !== undefined) window.location.href = '/api/download?path=' + encodeURIComponent(t.dataset.dl) + '&download=1';
    else if (t.dataset.rename !== undefined) doRename(t.dataset.rename);
    else if (t.dataset.del !== undefined) doDelete([t.dataset.del]);
  });

  // 选择
  $('fileBody').addEventListener('change', (ev) => {
    if (ev.target.dataset.check !== undefined) {
      const p = ev.target.dataset.check;
      if (ev.target.checked) state.selected.add(p);
      else state.selected.delete(p);
      updateBulkBar();
    }
  });
  $('checkAll').addEventListener('change', (ev) => {
    document.querySelectorAll('#fileBody input[data-check]').forEach((cb) => {
      cb.checked = ev.target.checked;
      if (ev.target.checked) state.selected.add(cb.dataset.check);
      else state.selected.delete(cb.dataset.check);
    });
    updateBulkBar();
  });
  $('btnBulkDelete').addEventListener('click', () => doDelete([...state.selected]));

  // 搜索结果
  $('backFromSearch').addEventListener('click', () => loadDir());
  $('searchBody').addEventListener('click', (ev) => {
    const t = ev.target.closest('button');
    if (!t) return;
    if (t.dataset.goto !== undefined) loadDir(t.dataset.goto);
    else if (t.dataset.del !== undefined) doDelete([t.dataset.del]);
  });

  // 回收站
  $('backFromTrash').addEventListener('click', () => loadDir());
  $('btnEmptyTrash').addEventListener('click', async () => {
    if (!confirm('清空回收站？所有文件将被永久删除，无法恢复。')) return;
    try {
      const d = await api('/api/trash/empty', { method: 'POST', body: {} });
      toast('已清空 ' + d.removed + ' 项');
      loadTrash();
    } catch (e) { toast(e.message, true); }
  });
  $('trashBody').addEventListener('click', async (ev) => {
    const t = ev.target.closest('button');
    if (!t) return;
    try {
      if (t.dataset.restore !== undefined) {
        await api('/api/trash/restore', { method: 'POST', body: { id: t.dataset.restore } });
        toast('已还原');
        loadTrash();
      } else if (t.dataset.purge !== undefined) {
        if (confirm('彻底删除该项？无法恢复。')) {
          await api('/api/trash/delete', { method: 'POST', body: { id: t.dataset.purge } });
          toast('已彻底删除');
          loadTrash();
        }
      }
    } catch (e) { toast(e.message, true); }
  });

  // 文件/文件夹选择上传
  $('fileInput').addEventListener('change', (ev) => {
    uploadFiles(listFromFileInput(ev.target.files));
    ev.target.value = '';
  });
  $('dirInput').addEventListener('change', (ev) => {
    uploadFiles(listFromFileInput(ev.target.files));
    ev.target.value = '';
  });

  // 拖拽上传
  let dragDepth = 0;
  document.addEventListener('dragenter', (e) => {
    if (state.view !== 'files') return;
    e.preventDefault();
    dragDepth++;
    $('dropOverlay').classList.remove('hidden');
  });
  document.addEventListener('dragover', (e) => {
    if (state.view === 'files') e.preventDefault();
  });
  document.addEventListener('dragleave', () => {
    dragDepth--;
    if (dragDepth <= 0) {
      dragDepth = 0;
      $('dropOverlay').classList.add('hidden');
    }
  });
  document.addEventListener('drop', (e) => {
    e.preventDefault();
    dragDepth = 0;
    $('dropOverlay').classList.add('hidden');
    if (state.view === 'files' && e.dataTransfer && e.dataTransfer.files.length) {
      listFromDataTransfer(e.dataTransfer).then(uploadFiles);
    }
  });

  // 文本编辑器
  $('editorSave').addEventListener('click', saveEditor);
  $('editorClose').addEventListener('click', () => closeEditor(false));
  $('editorBody').addEventListener('input', () => { editorDirty = true; });
  $('editorBody').addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
      e.preventDefault();
      saveEditor();
    } else if (e.key === 'Escape') {
      closeEditor(false);
    }
  });
}

/* ---------- 启动 ---------- */

async function init() {
  bindEvents();
  try {
    const me = await api('/api/me');
    enterApp(me.username);
  } catch (e) {
    showLogin();
  }
}

init();