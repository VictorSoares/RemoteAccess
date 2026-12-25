// RemoteAccess AnyDesk Portable Edition - Client & Host Engine

function getLocalCookie(name) {
  const match = document.cookie.match(new RegExp('(^| )' + name + '=([^;]+)'));
  return match ? decodeURIComponent(match[2]) : '';
}

// Automatic CSRF / Local Token injector for all internal API requests
(function() {
  const origFetch = window.fetch;
  window.fetch = function(url, options = {}) {
    options = options || {};
    options.headers = options.headers || {};
    const token = getLocalCookie('ra_local_token');
    if (token) {
      if (options.headers instanceof Headers) {
        if (!options.headers.has('X-Local-Token')) {
          options.headers.set('X-Local-Token', token);
        }
      } else if (Array.isArray(options.headers)) {
        options.headers.push(['X-Local-Token', token]);
      } else {
        options.headers['X-Local-Token'] = token;
      }
    }
    return origFetch.call(this, url, options);
  };
})();

let myHostInfo = {
  id: '',
  alias: '',
  pwd: '',
  rawPwd: '',
  autoStart: false,
  signalingURL: '',
  cloudStatus: 'local'
};

let signalingWS = null;
let peerConnection = null;
let inputChannel = null;
let videoChannel = null;
let audioChannel = null;
let remoteAudioMuted = false;
let nextRemoteAudioPlayTime = 0;
let isConnected = false;
let currentTab = 'host';
let pwdVisible = false;
let currentClientSessionId = 'c_' + Math.random().toString(36).substring(2, 9);
let currentTargetId = '';
let logsModalOpen = false;
let pingIntervalTimer = null;
let sessionPollingTimer = null;
let isMouseDown = false;
let externalChatWindow = null;
const chatBroadcast = ('BroadcastChannel' in window) ? new BroadcastChannel('remoteaccess_chat') : null;
let bytesReceived = 0;
let totalSessionBytes = 0;

let lastUserActivity = Date.now();
let sessionStartTime = 0;
let sessionStatsTimer = null;

function recordUserActivity() {
  lastUserActivity = Date.now();
  const banner = document.getElementById('inactivity-warning-banner');
  if (banner && banner.style.display !== 'none') {
    banner.style.display = 'none';
  }
}

function openExternalChat() {
  const w = 380;
  const h = 520;
  const screenW = (window.screen && window.screen.availWidth) ? window.screen.availWidth : 1280;
  const screenH = (window.screen && window.screen.availHeight) ? window.screen.availHeight : 720;
  const left = Math.max(0, screenW - w - 24);
  const top = Math.max(0, screenH - h - 48);

  if (externalChatWindow && !externalChatWindow.closed) {
    try {
      externalChatWindow.focus();
      return;
    } catch(e) {}
  }

  externalChatWindow = window.open(
    '/chat.html',
    'RemoteAccessChatPopup',
    `width=${w},height=${h},left=${left},top=${top},resizable=yes,scrollbars=no,status=no,location=no,toolbar=no,menubar=no`
  );
  if (externalChatWindow) {
    try {
      externalChatWindow.focus();
    } catch(e) {}
  }
}

// Performance counters
let frameCount = 0;
let lastFpsTime = performance.now();
let lastPingTime = 0;

const canvas = document.getElementById('screen-canvas');
const ctx = canvas.getContext('2d');
const viewerContainer = document.getElementById('viewer-container');

// Dialog helper for Custom In-App Glassmorphic Modals
let dialogResolve = null;

function toggleTargetPwdVisibility() {
  const input = document.getElementById('target-pwd');
  const eye = document.getElementById('btn-target-pwd-eye');
  if (!input) return;
  if (input.type === 'password') {
    input.type = 'text';
    if (eye) eye.innerText = '🙈';
  } else {
    input.type = 'password';
    if (eye) eye.innerText = '👁️';
  }
}

function showModalAlert(title, message, icon = 'ℹ️') {
  return new Promise((resolve) => {
    dialogResolve = resolve;
    document.getElementById('dialog-icon').innerText = icon;
    document.getElementById('dialog-title').innerText = title;
    document.getElementById('dialog-message').innerText = message;
    const container = document.getElementById('dialog-input-container');
    if (container) container.style.display = 'none';
    const input = document.getElementById('dialog-input');
    if (input) input.style.display = 'none';
    const eye = document.getElementById('dialog-pwd-eye');
    if (eye) eye.style.display = 'none';
    document.getElementById('dialog-btn-cancel').style.display = 'none';
    document.getElementById('dialog-btn-ok').innerText = 'OK';
    document.getElementById('app-dialog-modal').style.display = 'flex';
  });
}

function showModalConfirm(title, message, icon = '⚠️', okText = 'Confirmar', cancelText = 'Cancelar') {
  return new Promise((resolve) => {
    dialogResolve = resolve;
    document.getElementById('dialog-icon').innerText = icon;
    document.getElementById('dialog-title').innerText = title;
    document.getElementById('dialog-message').innerText = message;
    const container = document.getElementById('dialog-input-container');
    if (container) container.style.display = 'none';
    const input = document.getElementById('dialog-input');
    if (input) input.style.display = 'none';
    const eye = document.getElementById('dialog-pwd-eye');
    if (eye) eye.style.display = 'none';
    document.getElementById('dialog-btn-cancel').innerText = cancelText;
    document.getElementById('dialog-btn-cancel').style.display = 'inline-block';
    document.getElementById('dialog-btn-ok').innerText = okText;
    document.getElementById('app-dialog-modal').style.display = 'flex';
  });
}

function showModalPrompt(title, message, defaultValue = '', icon = '✏️', okText = 'Salvar', cancelText = 'Cancelar', inputType = '') {
  return new Promise((resolve) => {
    dialogResolve = resolve;
    document.getElementById('dialog-icon').innerText = icon;
    document.getElementById('dialog-title').innerText = title;
    document.getElementById('dialog-message').innerText = message;
    const container = document.getElementById('dialog-input-container');
    const input = document.getElementById('dialog-input');
    const eye = document.getElementById('dialog-pwd-eye');

    const isPwd = inputType === 'password' ||
                  title.toLowerCase().includes('senha') ||
                  title.toLowerCase().includes('password') ||
                  message.toLowerCase().includes('senha') ||
                  message.toLowerCase().includes('password');

    if (container) container.style.display = 'block';
    if (input) {
      input.style.display = 'block';
      input.type = isPwd ? 'password' : 'text';
      input.value = defaultValue;
    }
    if (eye) {
      eye.style.display = isPwd ? 'block' : 'none';
      eye.innerText = '👁️';
    }

    document.getElementById('dialog-btn-cancel').innerText = cancelText;
    document.getElementById('dialog-btn-cancel').style.display = 'inline-block';
    document.getElementById('dialog-btn-ok').innerText = okText;
    document.getElementById('app-dialog-modal').style.display = 'flex';
    setTimeout(() => {
      if (input) {
        input.focus();
        input.select();
      }
    }, 60);
  });
}

function toggleDialogPwdVisibility() {
  const input = document.getElementById('dialog-input');
  const eye = document.getElementById('dialog-pwd-eye');
  if (!input) return;
  if (input.type === 'password') {
    input.type = 'text';
    if (eye) eye.innerText = '🙈';
  } else {
    input.type = 'password';
    if (eye) eye.innerText = '👁️';
  }
}

function closeAppDialog(result) {
  const modal = document.getElementById('app-dialog-modal');
  modal.style.display = 'none';
  const container = document.getElementById('dialog-input-container');
  const input = document.getElementById('dialog-input');
  const eye = document.getElementById('dialog-pwd-eye');
  const isPrompt = (container && container.style.display !== 'none') || (input && input.style.display !== 'none');
  const val = input ? input.value : '';
  if (input) {
    input.value = '';
    input.type = 'text';
  }
  if (eye) eye.style.display = 'none';
  if (dialogResolve) {
    if (isPrompt) {
      dialogResolve(result ? val : null);
    } else {
      dialogResolve(result);
    }
    dialogResolve = null;
  }
}

// Initialize application
window.addEventListener('DOMContentLoaded', async () => {
  const dlgInput = document.getElementById('dialog-input');
  if (dlgInput) {
    dlgInput.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') {
        e.preventDefault();
        closeAppDialog(true);
      } else if (e.key === 'Escape') {
        e.preventDefault();
        closeAppDialog(false);
      }
    });
  }

  // Auto-hide top toolbar in viewer mode: ONLY activates when mouse pauses (dwells) in top-center zone
  let desktopDockDwellTimer = null;
  window.addEventListener('mousemove', (e) => {
    if (!isConnected) return;
    const dock = document.getElementById('viewer-toolbar');
    if (!dock) return;

    const screenWidth = window.innerWidth || document.documentElement.clientWidth || 1280;
    const centerX = screenWidth / 2;
    // Strict central trigger zone: 280px wide (±140px from center) and top edge (<= 14px)
    const inCentralZone = Math.abs(e.clientX - centerX) <= 140 && e.clientY <= 14;

    if (inCentralZone) {
      if (!desktopDockDwellTimer && !dock.classList.contains('dock-visible')) {
        desktopDockDwellTimer = setTimeout(() => {
          dock.classList.add('dock-visible');
          desktopDockDwellTimer = null;
        }, 280);
      }
    } else {
      if (desktopDockDwellTimer) {
        clearTimeout(desktopDockDwellTimer);
        desktopDockDwellTimer = null;
      }
      if (e.clientY > 85 && !dock.matches(':hover') && !dock.matches(':focus-within')) {
        dock.classList.remove('dock-visible');
      }
    }
  });

  const tabHandle = document.getElementById('viewer-tab-handle');
  if (tabHandle) {
    tabHandle.addEventListener('mouseenter', () => {
      if (!desktopDockDwellTimer) {
        desktopDockDwellTimer = setTimeout(() => {
          const dock = document.getElementById('viewer-toolbar');
          if (dock) dock.classList.add('dock-visible');
          desktopDockDwellTimer = null;
        }, 200);
      }
    });
    tabHandle.addEventListener('mouseleave', () => {
      if (desktopDockDwellTimer) {
        clearTimeout(desktopDockDwellTimer);
        desktopDockDwellTimer = null;
      }
    });
    tabHandle.addEventListener('click', () => {
      const dock = document.getElementById('viewer-toolbar');
      if (dock) dock.classList.toggle('dock-visible');
    });
  }

  // Zero-latency BroadcastChannel for synchronization with external chat popup (chat.html)
  if (chatBroadcast) {
    chatBroadcast.onmessage = (event) => {
      const data = event.data;
      if (data && data.action === 'send' && data.text) {
        if (isConnected) {
          sendControl({ t: 'chat', text: data.text });
          const container = document.getElementById('chat-messages');
          if (container) {
            const msgEl = document.createElement('div');
            msgEl.style.alignSelf = 'flex-end';
            msgEl.style.background = 'rgba(59, 130, 246, 0.4)';
            msgEl.style.padding = '0.4rem 0.75rem';
            msgEl.style.borderRadius = '8px';
            msgEl.style.maxWidth = '85%';
            msgEl.innerHTML = `<strong style="color: #93c5fd; font-size: 0.75rem;">Você</strong><div style="margin-top: 0.15rem;">${data.text}</div>`;
            container.appendChild(msgEl);
            container.scrollTop = container.scrollHeight;
          }
        }
      }
    };
  }

  // Smooth visibility recovery when window is minimized and restored
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') {
      isRenderingFrame = false;
      if (pendingBlob) {
        const next = pendingBlob;
        pendingBlob = null;
        renderRawBlob(next);
      }
      if (isConnected) {
        sendControl({ t: 'ping', ts: performance.now() });
      }
    }
  });

  loadRecentConnections();
  initFloatingTooltips();
  await fetchHostInfo();
  await fetchSystemInfo();
  await refreshLogs();
  connectSignaling();
  setupCanvasEvents();
  setupKeyboardEvents();

  sessionPollingTimer = setInterval(() => {
    fetchHostInfo();
    fetchSessionStatus();
    refreshLogs();
  }, 1000);
});

function switchTab(tab) {
  currentTab = tab;
  document.getElementById('tab-host-btn').classList.toggle('active', tab === 'host');
  document.getElementById('tab-client-btn').classList.toggle('active', tab === 'client');
  const fleetBtn = document.getElementById('tab-fleet-btn');
  if (fleetBtn) fleetBtn.classList.toggle('active', tab === 'fleet');
  document.getElementById('host-view').style.display = tab === 'host' ? 'block' : 'none';
  document.getElementById('client-view').style.display = tab === 'client' ? 'block' : 'none';
  const fleetView = document.getElementById('fleet-view');
  if (fleetView) fleetView.style.display = tab === 'fleet' ? 'block' : 'none';
  if (tab === 'fleet') {
    loadFleetTab();
  }
}

let isInputBlocked = false;
let isObserverMode = false;
let currentRemoteCursor = 'default';
let isScale1to1 = false;
let isCurtainActive = false;
let isAutoLockActive = false;

function toggleObserverMode() {
  isObserverMode = !isObserverMode;
  const btn = document.getElementById('btn-toggle-observer');
  const icon = document.getElementById('observer-mode-icon');
  const label = document.getElementById('observer-mode-label');
  if (!isObserverMode) {
    if (btn) {
      btn.classList.remove('btn-observer-active');
      btn.style.background = 'rgba(34, 197, 94, 0.2)';
      btn.style.color = '#4ade80';
      btn.style.borderColor = 'rgba(34, 197, 94, 0.4)';
    }
    if (icon) icon.innerText = '🖱️';
    if (label) label.innerText = 'Controlando';
    if (canvas) canvas.style.cursor = currentRemoteCursor || 'default';
  } else {
    if (btn) {
      btn.classList.add('btn-observer-active');
      btn.style.background = 'rgba(239, 68, 68, 0.2)';
      btn.style.color = '#f87171';
      btn.style.borderColor = 'rgba(239, 68, 68, 0.4)';
    }
    if (icon) icon.innerText = '👁️';
    if (label) label.innerText = 'Observador';
    if (canvas) canvas.style.cursor = 'default';
  }
}

function toggleScreenScale() {
  isScale1to1 = !isScale1to1;
  const wrapper = document.getElementById('canvas-wrapper');
  const label = document.getElementById('scale-mode-label');
  if (isScale1to1) {
    if (wrapper) wrapper.classList.add('scale-1-1');
    if (label) label.innerText = '1:1 (Original)';
    showToast('🔍 Escala 100% (Original) ativada com navegação livre.');
  } else {
    if (wrapper) wrapper.classList.remove('scale-1-1');
    if (label) label.innerText = 'Ajustar';
    showToast('🔍 Escala ajustada à janela.');
  }
}

function togglePrivacyCurtain() {
  if (!isConnected) return;
  isCurtainActive = !isCurtainActive;
  const btn = document.getElementById('btn-toggle-curtain');
  if (isCurtainActive) {
    sendControl({ t: 'sys_cmd', cmd: 'curtain_on' });
    if (btn) btn.classList.add('active');
    showToast('🕶️ Modo Cortina ATIVADO: Tela física do cliente ocultada.');
  } else {
    sendControl({ t: 'sys_cmd', cmd: 'curtain_off' });
    if (btn) btn.classList.remove('active');
    showToast('🕶️ Modo Cortina DESATIVADO: Tela física restaurada.');
  }
}

function toggleAutoLockOnDisconnect() {
  if (!isConnected) return;
  isAutoLockActive = !isAutoLockActive;
  const btn = document.getElementById('btn-toggle-autolock');
  const icon = document.getElementById('autolock-toggle-icon');
  if (isAutoLockActive) {
    sendControl({ t: 'sys_cmd', cmd: 'autolock_on' });
    if (btn) btn.classList.add('active');
    if (icon) icon.innerText = '🔒';
    showToast('🔒 Auto-Lock ATIVADO: Máquina será bloqueada ao desconectar.');
  } else {
    sendControl({ t: 'sys_cmd', cmd: 'autolock_off' });
    if (btn) btn.classList.remove('active');
    if (icon) icon.innerText = '🔓';
    showToast('🔓 Auto-Lock DESATIVADO.');
  }
}

async function fetchHostInfo() {
  try {
    const res = await fetch('/api/host-info');
    const data = await res.json();
    myHostInfo.id = data.id;
    myHostInfo.alias = data.alias || 'Meu PC';
    myHostInfo.rawPwd = data.password;
    myHostInfo.autoStart = data.auto_start;
    myHostInfo.signalingURL = data.signaling_url || '';
    myHostInfo.cloudStatus = data.cloud_status || 'local';
    if (typeof updatePasswordlessUI === 'function') {
      updatePasswordlessUI(data.passwordless_remaining_sec || 0);
    }
    
    document.getElementById('my-id').innerText = formatID(data.id);
    const aliasEl = document.getElementById('my-alias');
    if (aliasEl) aliasEl.innerText = myHostInfo.alias;
    
    const adminBadge = document.getElementById('admin-privilege-badge');
    const btnElevateLabel = document.getElementById('btn-elevate-label');
    if (data.is_admin) {
      if (adminBadge) {
        adminBadge.className = 'badge-fixed badge-admin';
        adminBadge.innerText = '🛡️ Administrador (Acesso Total UAC)';
      }
      if (btnElevateLabel) btnElevateLabel.innerText = 'Admin Ativo';
    } else {
      if (adminBadge) {
        adminBadge.className = 'badge-fixed badge-user';
        adminBadge.innerText = '🛡️ Usuário Padrão (Portátil)';
      }
      if (btnElevateLabel) btnElevateLabel.innerText = 'Modo Admin';
    }

    // Process installation state (AnyDesk style)
    const installBanner = document.getElementById('install-banner');
    const btnInstallHeader = document.getElementById('btn-install-header');
    const btnInstallLabel = document.getElementById('btn-install-label');
    if (data.is_installed) {
      if (installBanner) installBanner.style.display = 'none';
      if (btnInstallLabel) btnInstallLabel.innerText = 'Instalado';
      if (btnInstallHeader) {
        btnInstallHeader.title = 'RemoteAccess já está instalado em Arquivos de Programas';
        btnInstallHeader.style.opacity = '0.7';
      }
    } else {
      if (installBanner) installBanner.style.display = 'flex';
      if (btnInstallLabel) btnInstallLabel.innerText = 'Instalar';
      if (btnInstallHeader) {
        btnInstallHeader.title = 'Instalar o RemoteAccess no sistema (Program Files)';
        btnInstallHeader.style.opacity = '1';
      }
    }

    document.getElementById('autostart-toggle').checked = !!data.auto_start;
    const saveLogEl = document.getElementById('savelog-toggle');
    if (saveLogEl) saveLogEl.checked = !!data.save_log_file;
    updatePasswordDisplay();
    updateNetworkBadge(data.cloud_status, data.signaling_url);
  } catch (err) {
    console.error('Failed to fetch host info:', err);
  }
}

async function handleInstallSystem() {
  const confirmed = await showModalConfirm(
    'Instalar RemoteAccess no Computador',
    '📥 Deseja instalar o RemoteAccess permanentemente neste computador?\n\n' +
    '• Será instalado em C:\\Program Files\\RemoteAccess\n' +
    '• Ficará disponível no Painel de Controle (Programas e Recursos)\n' +
    '• Terá privilégios totais para controle de telas de Administrador e UAC\n' +
    '• Atalho oficial no Menu Iniciar e suporte a inicialização automática',
    '📥',
    'Instalar no Sistema',
    'Cancelar'
  );
  if (confirmed) {
    try {
      const res = await fetch('/api/install', { method: 'POST' });
      const data = await res.json();
      if (data.status === 'ok') {
        await showModalAlert('Instalação em Andamento', 'Confirme a janela do Controle de Conta de Usuário (UAC) na tela para concluir a instalação.', '🚀');
      } else {
        await showModalAlert('Erro', data.message || 'Falha ao instalar o RemoteAccess.', '❌');
      }
    } catch (e) {
      await showModalAlert('Erro', 'Falha ao solicitar instalação no sistema.', '❌');
    }
  }
}

async function handleElevateOrInstall() {
  const confirmed = await showModalConfirm(
    'Executar como Administrador',
    '🛡️ Deseja reiniciar o RemoteAccess com privilégios de Administrador?\n\n' +
    'Isso permite que o operador remoto consiga controlar janelas elevadas do Windows (UAC, Gerenciador de Tarefas, Regedit e instaladores) sem bloqueio do mouse/teclado.',
    '🛡️',
    'Elevar para Admin',
    'Cancelar'
  );
  if (confirmed) {
    try {
      const res = await fetch('/api/elevate', { method: 'POST' });
      const data = await res.json();
      if (data.status === 'ok') {
        await showModalAlert('Elevação Solicitada', 'Confirme a janela do Controle de Conta de Usuário (UAC) na tela para reiniciar como Administrador.', '🚀');
      }
    } catch (e) {
      await showModalAlert('Erro', 'Falha ao solicitar elevação de privilégios.', '❌');
    }
  }
}

async function openCustomAliasModal() {
  const current = myHostInfo.alias || '';
  const newAlias = await showModalPrompt('Alterar Apelido', 'Digite o novo apelido/nome de identificação para este computador:', current, '🏷️');
  if (!newAlias || newAlias.trim() === '') return;

  try {
    const res = await fetch('/api/set-alias', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ alias: newAlias.trim() })
    });
    const data = await res.json();
    if (data.status === 'ok') {
      myHostInfo.alias = data.alias;
      const aliasEl = document.getElementById('my-alias');
      if (aliasEl) aliasEl.innerText = data.alias;
      await showModalAlert('Apelido Atualizado', 'Apelido do computador atualizado com sucesso!', '✅');
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro ao salvar novo apelido.', '❌');
  }
}

async function toggleSaveLogFile(e) {
  const enable = e.target.checked;
  try {
    const res = await fetch('/api/set-log-file', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enable: enable })
    });
    const data = await res.json();
    if (data.status === 'ok') {
      if (enable) {
        await showModalAlert('Logs em Disco', 'Gravação de arquivo de log em disco ativada (%APPDATA%\\RemoteAccess\\remoteaccess.log).', '📜');
      } else {
        await showModalAlert('Logs em Disco', 'Gravação de arquivo de log desativada. A pasta permanecerá limpa.', '🧹');
      }
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro ao salvar configuração de log.', '❌');
    e.target.checked = !enable;
  }
}

function sendSystemAction(action) {
  if (!isConnected || !action) return;
  sendControl({ t: 'sys_cmd', cmd: action });
}

function toggleBlockInput() {
  if (!isConnected) return;
  isInputBlocked = !isInputBlocked;
  sendControl({ t: 'sys_cmd', cmd: 'block_input', block: isInputBlocked });
  const btn = document.getElementById('btn-block-input');
  if (btn) {
    btn.classList.toggle('btn-active', isInputBlocked);
    btn.innerText = isInputBlocked ? '🔒 Entrada Bloqueada' : '🚫 Bloquear Entrada';
  }
}

function getCanvasCoords(e) {
  const rect = canvas.getBoundingClientRect();
  const nativeWidth = canvas.width || 1920;
  const nativeHeight = canvas.height || 1080;
  
  // Calculate aspect ratios
  const containerRatio = rect.width / rect.height;
  const imageRatio = nativeWidth / nativeHeight;

  let actualWidth, actualHeight, offsetX, offsetY;

  if (containerRatio > imageRatio) {
    // Letterbox on sides (pillarbox)
    actualHeight = rect.height;
    actualWidth = rect.height * imageRatio;
    offsetX = (rect.width - actualWidth) / 2;
    offsetY = 0;
  } else {
    // Letterbox on top & bottom
    actualWidth = rect.width;
    actualHeight = rect.width / imageRatio;
    offsetX = 0;
    offsetY = (rect.height - actualHeight) / 2;
  }

  const mouseX = e.clientX - rect.left - offsetX;
  const mouseY = e.clientY - rect.top - offsetY;

  const ratioX = mouseX / actualWidth;
  const ratioY = mouseY / actualHeight;

  return {
    x: Math.max(0, Math.min(1, ratioX)),
    y: Math.max(0, Math.min(1, ratioY))
  };
}

async function fetchSystemInfo() {
  try {
    const res = await fetch('/api/system-info');
    const data = await res.json();
    if (data.hostname) document.getElementById('sys-hostname').innerText = data.hostname;
    if (data.os) document.getElementById('sys-os').innerText = data.os;
    if (data.mac) {
      const macEl = document.getElementById('sys-mac');
      if (macEl) macEl.innerText = data.mac;
    }
    if (data.monitors) {
      document.getElementById('sys-monitors').innerText = `${data.monitors} Monitor(es)`;
    }
  } catch (err) {}
}

function updateViewerMonitors(count, activeMon) {
  const monSelect = document.getElementById('viewer-monitor-select');
  if (!monSelect) return;
  const currentVal = monSelect.value;
  monSelect.innerHTML = '';
  const total = Math.max(2, count || 2);
  const monWrap = document.getElementById('viewer-mon-wrap');
  if (monWrap) {
    monWrap.style.display = 'inline-flex';
  }
  for (let i = 0; i < total; i++) {
    const opt = document.createElement('option');
    opt.value = i;
    opt.innerText = `🖥️ Mon ${i + 1}`;
    monSelect.appendChild(opt);
  }
  const optAll = document.createElement('option');
  optAll.value = -1;
  optAll.innerText = '🌐 Ambas as Telas';
  monSelect.appendChild(optAll);
  if (activeMon !== undefined && parseInt(activeMon) >= -1 && parseInt(activeMon) < total) {
    monSelect.value = parseInt(activeMon);
  } else if (currentVal && parseInt(currentVal) < total) {
    monSelect.value = currentVal;
  } else {
    monSelect.value = 0;
  }
}

let hostChatOpen = false;
let lastSeenHostMsgCount = 0;

async function fetchSessionStatus() {
  try {
    const res = await fetch('/api/session-status');
    const data = await res.json();
    const box = document.getElementById('active-session-box');
    const reqBox = document.getElementById('incoming-request-box');

    if (data.has_pending_request && data.pending_request) {
      if (reqBox) {
        reqBox.style.display = 'flex';
        const pr = data.pending_request;
        const aliasEl = document.getElementById('incoming-client-alias');
        if (aliasEl) aliasEl.innerText = pr.client_alias || 'Operador Remoto';
        const idEl = document.getElementById('incoming-client-id');
        if (idEl) idEl.innerText = formatID(pr.client_id || '');
        const timerEl = document.getElementById('incoming-timer');
        if (timerEl) timerEl.innerText = `${pr.seconds_left}s`;
      }
    } else {
      if (reqBox) reqBox.style.display = 'none';
    }

    if (data.active) {
      box.style.display = 'flex';
      const clientLabel = data.client_alias ? `${data.client_alias} (${formatID(data.client_id)})` : (data.client_id || 'Controlador');
      document.getElementById('host-session-client-id').innerText = clientLabel;
      const m = Math.floor(data.duration / 60).toString().padStart(2, '0');
      const s = (data.duration % 60).toString().padStart(2, '0');
      document.getElementById('host-session-duration').innerText = `${m}:${s}`;
      updateHostControlUI(data.remote_control_enabled !== false);
      await refreshHostChat();
    } else {
      if (box) box.style.display = 'none';
      const chatSec = document.getElementById('host-chat-container');
      if (chatSec) chatSec.style.display = 'none';
      const floatingDrawer = document.getElementById('host-floating-chat-drawer');
      if (floatingDrawer) floatingDrawer.style.display = 'none';
      const badge = document.getElementById('host-chat-badge');
      if (badge) {
        badge.innerText = '0';
        badge.style.display = 'none';
      }
      const chatMessages = document.getElementById('host-chat-messages');
      if (chatMessages && lastSeenHostMsgCount > 0) {
        chatMessages.innerHTML = '<div class="chat-intro">💬 Bate-papo em tempo real com o operador remoto.</div>';
      }
      const floatMessages = document.getElementById('host-floating-chat-messages');
      if (floatMessages && lastSeenHostMsgCount > 0) {
        floatMessages.innerHTML = '<div class="chat-intro">Sessão de chat conectada com o operador remoto</div>';
      }
      hostChatOpen = false;
      lastSeenHostMsgCount = 0;
      hideHostToast();
    }
  } catch (err) {}
}

async function respondIncomingRequest(accepted) {
  try {
    const endpoint = accepted ? '/api/accept-connection' : '/api/reject-connection';
    const body = accepted ? {
      allow_input: document.getElementById('perm-input') ? document.getElementById('perm-input').checked : true,
      allow_files: document.getElementById('perm-files') ? document.getElementById('perm-files').checked : true,
      allow_audio: document.getElementById('perm-audio') ? document.getElementById('perm-audio').checked : true,
    } : {};

    await fetch(endpoint, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    });
    const reqBox = document.getElementById('incoming-request-box');
    if (reqBox) reqBox.style.display = 'none';
    await fetchSessionStatus();
  } catch (err) {
    console.error('Erro ao responder pedido de conexão:', err);
  }
}

async function toggleHostRemoteControl() {
  try {
    const res = await fetch('/api/host-toggle-control', { method: 'POST' });
    const data = await res.json();
    if (data.status === 'ok') {
      updateHostControlUI(data.remote_control_enabled);
      if (typeof showToast === 'function') {
        showToast(data.remote_control_enabled ? '🖱️ Controle remoto ativado.' : '👁️ Controle remoto desativado (modo observação).');
      }
    }
  } catch (err) {
    console.error('Erro ao alternar controle remoto no host:', err);
  }
}

function updateHostControlUI(enabled) {
  const btn = document.getElementById('btn-host-control-toggle');
  const icon = document.getElementById('host-control-icon');
  const label = document.getElementById('host-control-label');
  if (!btn) return;
  if (enabled) {
    btn.classList.remove('paused');
    if (icon) icon.innerText = '🖱️';
    if (label) label.innerText = 'Desativar Controle';
    btn.title = 'Clique para pausar o controle do operador (somente visualização)';
  } else {
    btn.classList.add('paused');
    if (icon) icon.innerText = '👁️';
    if (label) label.innerText = 'Ativar Controle';
    btn.title = 'Clique para permitir que o operador controle mouse e teclado';
  }
}

let appAudioCtx = null;
function getAppAudioContext() {
  if (!appAudioCtx) {
    const AudioCtx = window.AudioContext || window.webkitAudioContext;
    if (AudioCtx) {
      appAudioCtx = new AudioCtx();
    }
  }
  if (appAudioCtx && appAudioCtx.state === 'suspended') {
    appAudioCtx.resume().catch(() => {});
  }
  return appAudioCtx;
}

function ensureAppAudioRunning() {
  if (appAudioCtx && appAudioCtx.state === 'suspended') {
    appAudioCtx.resume().catch(() => {});
  }
}
window.addEventListener('pointerdown', ensureAppAudioRunning);
window.addEventListener('keydown', ensureAppAudioRunning);

function toggleRemoteAudio() {
  remoteAudioMuted = !remoteAudioMuted;
  const btn = document.getElementById('btn-toggle-audio');
  const icon = document.getElementById('audio-toggle-icon');
  const label = document.getElementById('audio-toggle-label');
  if (remoteAudioMuted) {
    if (icon) icon.innerText = '🔇';
    if (label) label.innerText = 'Mudo';
    if (btn) {
      btn.style.background = 'rgba(239, 68, 68, 0.2)';
      btn.style.color = '#f87171';
      btn.style.borderColor = 'rgba(239, 68, 68, 0.4)';
    }
  } else {
    if (icon) icon.innerText = '🔊';
    if (label) label.innerText = 'Áudio';
    if (btn) {
      btn.style.background = 'rgba(34, 197, 94, 0.2)';
      btn.style.color = '#4ade80';
      btn.style.borderColor = 'rgba(34, 197, 94, 0.4)';
    }
    getAppAudioContext();
  }
}

function handleRemoteAudioData(buffer) {
  if (remoteAudioMuted) return;
  const ctx = getAppAudioContext();
  if (!ctx) return;

  if (ctx.state === 'suspended') {
    ctx.resume().catch(() => {});
    return;
  }

  const int16 = new Int16Array(buffer);
  const numFrames = Math.floor(int16.length / 2); // 2 canais estéreo
  if (numFrames === 0) return;

  const audioBuffer = ctx.createBuffer(2, numFrames, 48000);
  const ch0 = audioBuffer.getChannelData(0);
  const ch1 = audioBuffer.getChannelData(1);

  for (let i = 0; i < numFrames; i++) {
    ch0[i] = int16[i * 2] / 32768.0;
    ch1[i] = int16[i * 2 + 1] / 32768.0;
  }

  const source = ctx.createBufferSource();
  source.buffer = audioBuffer;
  source.connect(ctx.destination);

  const currentTime = ctx.currentTime;
  if (nextRemoteAudioPlayTime < currentTime || nextRemoteAudioPlayTime > currentTime + 0.25) {
    nextRemoteAudioPlayTime = currentTime + 0.04; // 40ms lead para suavização de jitter
  }

  try {
    source.start(nextRemoteAudioPlayTime);
    nextRemoteAudioPlayTime += audioBuffer.duration;
  } catch (e) {
    try { source.start(0); } catch (_) {}
  }
}

function playChatChime() {
  try {
    const ctx = getAppAudioContext();
    if (!ctx) return;
    const now = ctx.currentTime;
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();

    osc.type = 'sine';
    osc.frequency.setValueAtTime(587.33, now);
    osc.frequency.setValueAtTime(880, now + 0.09);

    gain.gain.setValueAtTime(0.35, now);
    gain.gain.exponentialRampToValueAtTime(0.001, now + 0.4);

    osc.connect(gain);
    gain.connect(ctx.destination);

    osc.start(now);
    osc.stop(now + 0.4);
  } catch(e) {}
}

let toastTimer = null;
function showChatToast(sender, text) {
  const isViewer = isConnected;
  const toastId = isViewer ? 'chat-toast-popup' : 'host-toast-popup';
  const toast = document.getElementById(toastId) || document.getElementById('chat-toast-popup');
  if (!toast) return;

  const titleEl = toast.querySelector('.chat-toast-title');
  const textEl = toast.querySelector('.chat-toast-text');
  if (titleEl) titleEl.innerText = `💬 Mensagem de ${sender}`;
  if (textEl) textEl.innerText = text;

  toast.style.display = 'flex';
  playChatChime();

  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    hideChatToast();
    hideHostToast();
  }, 8000);
}

function hideChatToast() {
  const toast = document.getElementById('chat-toast-popup');
  if (toast) toast.style.display = 'none';
}

function hideHostToast() {
  const toast = document.getElementById('host-toast-popup');
  if (toast) toast.style.display = 'none';
}

function handleToastClick() {
  hideChatToast();
  openExternalChat();
  const drawer = document.getElementById('chat-drawer');
  if (drawer) {
    drawer.style.display = 'flex';
    const input = document.getElementById('chat-input');
    if (input) setTimeout(() => input.focus(), 60);
  }
}

function handleHostToastClick() {
  hideHostToast();
  openExternalChat();
  toggleHostFloatingChat(true);
}

function toggleHostFloatingChat(forceOpen) {
  const drawer = document.getElementById('host-floating-chat-drawer');
  if (!drawer) return;
  if (forceOpen === true) {
    hostChatOpen = true;
  } else if (forceOpen === false) {
    hostChatOpen = false;
  } else {
    hostChatOpen = !hostChatOpen;
  }
  drawer.style.display = hostChatOpen ? 'flex' : 'none';
  if (hostChatOpen) {
    hideHostToast();
    const badge = document.getElementById('host-chat-badge');
    if (badge) {
      badge.innerText = '0';
      badge.style.display = 'none';
    }
    const container = document.getElementById('host-floating-chat-messages');
    if (container) container.scrollTop = container.scrollHeight;
    const input = document.getElementById('host-floating-chat-input');
    if (input) {
      setTimeout(() => { input.focus(); input.select(); }, 50);
      setTimeout(() => { input.focus(); }, 150);
    }
  }
}

async function refreshHostChat() {
  try {
    const res = await fetch('/api/chat-messages');
    const data = await res.json();
    if (!data.messages) return;

    const container = document.getElementById('host-chat-messages');
    const floatContainer = document.getElementById('host-floating-chat-messages');
    if (data.messages.length !== lastSeenHostMsgCount) {
      const prevCount = lastSeenHostMsgCount;
      lastSeenHostMsgCount = data.messages.length;

      const buildChatHTML = () => {
        let html = '';
        data.messages.forEach(msg => {
          const isMe = msg.sender.includes('Host') || msg.sender.includes('Você');
          html += `<div class="msg-bubble ${isMe ? 'msg-mine' : 'msg-other'}"><strong style="font-size: 0.72rem; opacity: 0.85;">${msg.sender}</strong><div>${msg.text}</div><div class="msg-meta">${msg.time}</div></div>`;
        });
        return html;
      };

      const chatHtml = buildChatHTML();
      if (container) {
        container.innerHTML = chatHtml;
        container.scrollTop = container.scrollHeight;
      }
      if (floatContainer) {
        floatContainer.innerHTML = chatHtml;
        floatContainer.scrollTop = floatContainer.scrollHeight;
      }

      const newSlice = data.messages.slice(prevCount);
      for (const msg of newSlice) {
        const isMe = msg.sender.includes('Host') || msg.sender.includes('Você');
        if (!isMe) {
          showChatToast(msg.sender, msg.text);
          playChatChime();
          toggleHostFloatingChat(true);
          const floatInput = document.getElementById('host-floating-chat-input');
          if (floatInput) setTimeout(() => floatInput.focus(), 80);
          if (chatBroadcast) {
            try {
              chatBroadcast.postMessage({ action: 'receive', sender: msg.sender, text: msg.text });
            } catch(e) {}
          }
          const badge = document.getElementById('host-chat-badge');
          if (badge && !hostChatOpen) {
            badge.innerText = parseInt(badge.innerText || '0') + 1;
            badge.style.display = 'inline-flex';
          }
          break;
        }
      }
    }
  } catch (err) {}
}

function toggleHostChat() {
  openExternalChat();
  toggleHostFloatingChat();
  const input = document.getElementById('host-floating-chat-input') || document.getElementById('host-chat-input');
  if (input && hostChatOpen) {
    setTimeout(() => { input.focus(); input.select(); }, 50);
    setTimeout(() => { input.focus(); }, 150);
  }
}

async function sendHostChatMessage(e) {
  if (e) e.preventDefault();
  const input = document.getElementById('host-chat-input');
  if (!input) return;
  const text = input.value.trim();
  if (!text) return;
  input.value = '';

  try {
    await fetch('/api/send-chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: text })
    });
    await refreshHostChat();
  } catch (err) {}
}

async function sendHostFloatingChatMessage(e) {
  if (e) e.preventDefault();
  const input = document.getElementById('host-floating-chat-input');
  if (!input) return;
  const text = input.value.trim();
  if (!text) return;
  input.value = '';

  try {
    await fetch('/api/send-chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: text })
    });
    await refreshHostChat();
  } catch (err) {}
}

async function kickActiveSession() {
  const confirmed = await showModalConfirm(
    'Encerrar Acesso Remoto',
    'Deseja realmente desconectar o operador remoto e encerrar a sessão imediatamente?',
    '🛑',
    'Encerrar Sessão',
    'Cancelar'
  );
  if (!confirmed) return;

  try {
    await fetch('/api/kick-session', { method: 'POST' });
    const box = document.getElementById('active-session-box');
    if (box) box.style.display = 'none';
    const chatSec = document.getElementById('host-chat-container');
    if (chatSec) chatSec.style.display = 'none';
    const floatingDrawer = document.getElementById('host-floating-chat-drawer');
    if (floatingDrawer) floatingDrawer.style.display = 'none';
    const badge = document.getElementById('host-chat-badge');
    if (badge) {
      badge.innerText = '0';
      badge.style.display = 'none';
    }
    const chatMessages = document.getElementById('host-chat-messages');
    if (chatMessages) {
      chatMessages.innerHTML = '<div class="chat-intro">💬 Bate-papo em tempo real com o operador remoto.</div>';
    }
    hostChatOpen = false;
    lastSeenHostMsgCount = 0;
    hideHostToast();
    await fetchSessionStatus();
    await showModalAlert('Sessão Encerrada', 'A sessão remota foi desconectada com sucesso.', '✅');
  } catch (err) {
    await showModalAlert('Erro', 'Falha ao encerrar a sessão remota.', '❌');
  }
}

function handleShortcutDropdown(cmd) {
  const select = document.getElementById('viewer-shortcuts-select');
  if (select) select.value = '';
  if (!cmd) return;
  sendSystemAction(cmd);
}

function handlePowerDropdown(action) {
  const select = document.getElementById('viewer-power-select');
  if (select) select.value = '';
  if (!action) return;
  if (action === 'elevate') {
    sendPowerAction('elevate');
  } else if (action === 'lock') {
    sendSystemAction('lock');
  } else if (action === 'reboot' || action === 'shutdown' || action === 'suspend') {
    sendPowerAction(action);
  }
}

async function sendPowerAction(action) {
  if (!isConnected) return;
  if (action === 'elevate') {
    const confirmed = await showModalConfirm('Solicitar Modo Administrador', '🛡️ Deseja solicitar privilégios de Administrador ao usuário no computador remoto?\n\nUma confirmação do Controle de Conta de Usuário (UAC) será exibida na tela dele. Ao aceitar, o RemoteAccess reiniciará elevado permitindo controle total de todas as telas protegidas.', '🛡️', 'Solicitar Agora', 'Cancelar');
    if (confirmed) {
      sendSystemAction('elevate');
      showToast('🛡️ Solicitação de Administrador transmitida ao host remoto.');
    }
    return;
  }
  if (action === 'reboot') {
    const confirmed = await showModalConfirm('Reiniciar Computador Remoto', '⚠️ Deseja realmente REINICIAR o computador remoto?\n\nO sistema será reiniciado em 5 segundos e você poderá reconectar assim que ele inicializar.', '🔄', 'Reiniciar', 'Cancelar');
    if (confirmed) {
      sendControl({ t: 'sys_cmd', cmd: 'reboot' });
      await showModalAlert('Comando Enviado', 'Comando de reinicialização enviado ao computador remoto.', '🚀');
    }
  } else if (action === 'shutdown') {
    const confirmed = await showModalConfirm('Desligar Computador Remoto', '🛑 ATENÇÃO: Deseja realmente DESLIGAR o computador remoto?\n\nEle será desligado completamente. Para ligá-lo novamente à distância, será necessário utilizar Wake-on-LAN (WoL).', '🛑', 'Desligar Agora', 'Cancelar');
    if (confirmed) {
      sendControl({ t: 'sys_cmd', cmd: 'shutdown' });
      await showModalAlert('Comando Enviado', 'Comando de desligamento enviado ao computador remoto.', '🛑');
    }
  } else if (action === 'suspend') {
    const confirmed = await showModalConfirm('Suspender Computador Remoto', '🌙 Deseja colocar o computador remoto em modo de SUSPENSÃO (Sleep/Repouso)?', '🌙', 'Suspender', 'Cancelar');
    if (confirmed) {
      sendControl({ t: 'sys_cmd', cmd: 'suspend' });
    }
  }
}

function updateNetworkBadge(status, url) {
  const dot = document.getElementById('status-indicator');
  const text = document.getElementById('status-text');

  if (!url || status === 'local') {
    dot.className = 'status-dot online';
    text.innerText = 'Pronto (Rede Local)';
  } else if (status === 'connected') {
    dot.className = 'status-dot online';
    text.innerText = 'Online (Nuvem Ativa)';
  } else if (status === 'connecting') {
    dot.className = 'status-dot';
    text.innerText = 'Conectando à Nuvem...';
  } else {
    dot.className = 'status-dot';
    text.innerText = 'Desconectado da Nuvem';
  }
}

async function toggleLogsModal() {
  const modal = document.getElementById('logs-modal');
  logsModalOpen = !logsModalOpen;
  modal.style.display = logsModalOpen ? 'flex' : 'none';
  if (logsModalOpen) {
    await refreshLogs();
  }
}

async function refreshLogs() {
  try {
    const res = await fetch('/api/logs');
    const data = await res.json();
    const modalContainer = document.getElementById('logs-container');
    const hostTerminal = document.getElementById('host-terminal-logs');
    
    let content = 'Nenhum log registrado ainda.';
    if (data.logs && data.logs.length > 0) {
      content = data.logs.join('\n');
    }

    if (modalContainer && (logsModalOpen || modalContainer.innerText !== content)) {
      modalContainer.innerText = content;
      modalContainer.scrollTop = modalContainer.scrollHeight;
    }

    if (hostTerminal) {
      hostTerminal.innerText = content;
      hostTerminal.scrollTop = hostTerminal.scrollHeight;
    }
  } catch (err) {
    console.error('Failed to fetch logs:', err);
  }
}

function formatID(id) {
  if (!id) return '--- ---';
  const clean = id.replace(/\D/g, '');
  if (clean.length > 3) {
    return clean.slice(0, 3) + ' ' + clean.slice(3);
  }
  return clean;
}

function updatePasswordDisplay() {
  const pwdEl = document.getElementById('my-pwd');
  if (pwdVisible) {
    pwdEl.innerText = myHostInfo.rawPwd;
  } else {
    pwdEl.innerText = '••••••••';
  }
}

function togglePasswordVisibility() {
  pwdVisible = !pwdVisible;
  updatePasswordDisplay();
}

async function openCustomPasswordModal() {
  const newPwd = await showModalPrompt('Definir Senha Fixa', 'Digite a nova senha fixa permanente que deseja usar para este computador (mínimo 3 caracteres):', myHostInfo.rawPwd, '🔑', 'Salvar', 'Cancelar', 'password');
  if (newPwd === null) return;
  if (!newPwd || newPwd.trim().length < 3) {
    await showModalAlert('Senha Inválida', 'A senha precisa ter pelo menos 3 caracteres.', '⚠️');
    return;
  }

  try {
    const res = await fetch('/api/set-password', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password: newPwd.trim() })
    });
    if (!res.ok) {
      const errText = await res.text();
      await showModalAlert('Erro', errText || 'Erro ao salvar nova senha.', '❌');
      return;
    }
    const data = await res.json();
    if (data.status === 'ok') {
      myHostInfo.rawPwd = data.password;
      updatePasswordDisplay();
      await showModalAlert('Senha Fixa Salva', 'Senha fixa salva com sucesso! Ela nunca mais mudará.', '✅');
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro ao salvar nova senha.', '❌');
  }
}

let hostPasswordlessRemaining = 0;
let hostPasswordlessInterval = null;

function renderHostPasswordlessButton() {
  const btn = document.getElementById('btn-host-passwordless');
  if (!btn) return;
  if (hostPasswordlessRemaining > 0) {
    btn.innerText = '🔓 Acesso Livre: ' + hostPasswordlessRemaining + 's (Clique para bloquear)';
    btn.style.background = 'rgba(16, 185, 129, 0.22)';
    btn.style.color = '#6ee7b7';
    btn.style.borderColor = 'rgba(16, 185, 129, 0.45)';
  } else {
    btn.innerText = '🔓 Liberar Sem Senha (1 min)';
    btn.style.background = 'rgba(245, 158, 11, 0.16)';
    btn.style.color = '#fcd34d';
    btn.style.borderColor = 'rgba(245, 158, 11, 0.35)';
  }
}

function updatePasswordlessUI(seconds) {
  hostPasswordlessRemaining = Math.max(0, parseInt(seconds || 0, 10));
  if (hostPasswordlessInterval) {
    clearInterval(hostPasswordlessInterval);
    hostPasswordlessInterval = null;
  }
  renderHostPasswordlessButton();
  if (hostPasswordlessRemaining > 0) {
    hostPasswordlessInterval = setInterval(() => {
      hostPasswordlessRemaining = Math.max(0, hostPasswordlessRemaining - 1);
      renderHostPasswordlessButton();
      if (hostPasswordlessRemaining <= 0) {
        clearInterval(hostPasswordlessInterval);
        hostPasswordlessInterval = null;
      }
    }, 1000);
  }
}

async function toggleHostPasswordless() {
  const enable = hostPasswordlessRemaining <= 0;
  try {
    const res = await fetch('/api/host-passwordless', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enable })
    });
    if (!res.ok) {
      const msg = await res.text();
      await showModalAlert('Erro', msg || 'Falha ao alterar liberação temporária.', '❌');
      return;
    }
    const data = await res.json();
    updatePasswordlessUI(data.passwordless_remaining_sec || 0);
  } catch (err) {
    await showModalAlert('Erro', 'Falha de comunicação ao alterar liberação temporária.', '❌');
  }
}

async function toggleAutoStart(e) {
  const enable = e.target.checked;
  try {
    const res = await fetch('/api/autostart', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enable: enable })
    });
    const data = await res.json();
    if (data.status === 'ok') {
      myHostInfo.autoStart = enable;
      if (enable) {
        await showModalAlert('Inicialização com Windows', 'RemoteAccess agora iniciará automaticamente em segundo plano com o Windows!', '🚀');
      } else {
        await showModalAlert('Inicialização com Windows', 'Inicialização automática desativada.', 'ℹ️');
      }
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro ao atualizar inicialização automática.', '❌');
    e.target.checked = !enable;
  }
}

function copyToClipboard(elementId) {
  const el = document.getElementById(elementId);
  const text = elementId === 'my-pwd' ? myHostInfo.rawPwd : el.innerText.replace(/\s+/g, '');
  navigator.clipboard.writeText(text).then(async () => {
    await showModalAlert('Copiado', 'Copiado para a área de transferência: ' + text, '📋');
  });
}

function updateHostConfig() {
  const q = parseInt(document.getElementById('host-quality').value);
  const fps = parseInt(document.getElementById('host-fps').value);
  fetch('/api/config', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ quality: q, fps: fps })
  });
}

async function openSignalingModal() {
  const current = myHostInfo.signalingURL || '';
  const newUrl = await showModalPrompt('Configurar Servidor Nuvem', 'Digite o endereço do seu servidor Render (ex: https://remoteaccess-ltwx.onrender.com ou deixe em branco para modo local):', current, '🌐');
  if (newUrl === null) return;

  try {
    const res = await fetch('/api/set-signaling', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ signaling_url: newUrl.trim() })
    });
    const data = await res.json();
    if (data.status === 'ok') {
      myHostInfo.signalingURL = data.signaling_url;
      await showModalAlert('Servidor Configurado', 'Servidor de Nuvem configurado com sucesso!', '✅');
      await fetchHostInfo();
      connectSignaling();
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro ao salvar servidor de sinalização.', '❌');
  }
}

function connectSignaling() {
  if (signalingWS) {
    try { signalingWS.close(); } catch(e) {}
  }

  let wsUrl = '';
  if (myHostInfo.signalingURL && myHostInfo.signalingURL.trim() !== '') {
    wsUrl = myHostInfo.signalingURL.trim();
    if (wsUrl.startsWith('https://')) wsUrl = 'wss://' + wsUrl.slice(8);
    if (wsUrl.startsWith('http://')) wsUrl = 'ws://' + wsUrl.slice(7);
    if (!wsUrl.startsWith('ws://') && !wsUrl.startsWith('wss://')) wsUrl = 'wss://' + wsUrl;
    wsUrl = wsUrl.replace(/\/$/, '');
    if (!wsUrl.endsWith('/ws')) wsUrl += '/ws';
  } else {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    wsUrl = `${protocol}//${window.location.host}/ws`;
  }

  try {
    signalingWS = new WebSocket(wsUrl);
  } catch (err) {
    return;
  }

  signalingWS.onopen = () => {
    console.log('[Signaling WS] Conectado a:', wsUrl);
  };

  signalingWS.onmessage = async (event) => {
    try {
      const msg = JSON.parse(event.data);

      switch (msg.action) {
        case 'status':
          if (msg.status === 'auth_ok') {
            hidePendingApprovalModal();
            openViewer();
            startPingLoop();
            await sendClientWebRTCOffer();
          } else if (msg.status === 'pending_approval') {
            showPendingApprovalModal(msg.alias || 'o computador remoto');
          }
          break;

        case 'error':
          hidePendingApprovalModal();
          if (peerConnection) {
            try { peerConnection.close(); } catch(e) {}
            peerConnection = null;
          }
          await showModalAlert('Conexão Não Autorizada', msg.message || 'Falha ao conectar com o computador remoto.', '❌');
          resetConnectButton();
          break;

        case 'answer':
          if (peerConnection) {
            await peerConnection.setRemoteDescription(new RTCSessionDescription({
              type: 'answer',
              sdp: msg.sdp
            }));
          }
          break;

        case 'candidate':
          if (peerConnection && msg.candidate) {
            await peerConnection.addIceCandidate(new RTCIceCandidate(msg.candidate));
          }
          break;

        case 'data':
          if (typeof msg.payload === 'string' && msg.payload.startsWith('{')) {
            try {
              const ctrl = JSON.parse(msg.payload);
              if (ctrl.t === 'pong') {
                const rtt = Math.max(1, Math.round(performance.now() - ctrl.ts));
                updateAppLatency(rtt);
              } else if (ctrl.t === 'chat') {
                appendChatMessage('Remoto', ctrl.text);
              } else if (ctrl.t === 'init_info' && ctrl.mon) {
                updateViewerMonitors(ctrl.mon);
              } else if (ctrl.t === 'fs_list_resp' || ctrl.t === 'fs_drives') {
                handleFSListResponse(ctrl);
              } else if (ctrl.t === 'fs_op_result') {
                handleFSOpResult(ctrl);
              } else if (ctrl.t === 'file_start') {
                handleIncomingFileStart(ctrl);
              } else if (ctrl.t === 'file_chunk') {
                handleIncomingFileChunk(ctrl);
              } else if (ctrl.t === 'file_end') {
                handleIncomingFileEnd(ctrl);
              }
            } catch(e) {}
          }
          break;

        case 'close':
          if (msg.status === 'session_timeout') {
            await handleSessionTimeout(msg.message);
            break;
          }
          const closeReason = msg.message || 'A sessão remota foi encerrada.';
          closeViewer();
          await showModalAlert('Sessão Encerrada', closeReason, 'ℹ️');
          break;
      }
    } catch (e) {
      console.error(e);
    }
  };

  signalingWS.onclose = () => {
    setTimeout(connectSignaling, 4000);
  };
}

// Client: Connect to Remote Host
function showPendingApprovalModal(targetName) {
  const btn = document.getElementById('btn-connect');
  if (btn) btn.innerHTML = '<span>⏳ Aguardando aceite...</span>';

  let modal = document.getElementById('pending-approval-modal');
  if (!modal) {
    modal = document.createElement('div');
    modal.id = 'pending-approval-modal';
    modal.style.cssText = 'position: fixed; inset: 0; background: rgba(0,0,0,0.7); backdrop-filter: blur(6px); display: flex; align-items: center; justify-content: center; z-index: 99999;';
    modal.innerHTML = `
      <div style="background: linear-gradient(135deg, #0f172a 0%, #1e293b 100%); border: 1px solid rgba(56, 189, 248, 0.4); border-radius: 16px; padding: 2rem; max-width: 440px; text-align: center; box-shadow: 0 20px 50px rgba(0,0,0,0.6); color: #fff;">
        <div style="font-size: 2.8rem; margin-bottom: 0.8rem; animation: pulse 1.5s infinite;">⏱️</div>
        <h3 style="font-size: 1.25rem; font-weight: 800; margin-bottom: 0.6rem; color: #38bdf8;">Aguardando Autorização</h3>
        <p style="font-size: 0.88rem; color: #94a3b8; line-height: 1.45; margin-bottom: 1.5rem;" id="pending-approval-text">
          Uma solicitação de acesso foi enviada para <strong>${targetName}</strong>. O usuário remoto precisa clicar em <strong>Aceitar</strong> para liberar a tela.
        </p>
        <button onclick="cancelPendingApproval()" style="background: rgba(239, 68, 68, 0.2); border: 1px solid rgba(239, 68, 68, 0.5); color: #fca5a5; font-weight: 700; font-size: 0.85rem; padding: 0.6rem 1.6rem; border-radius: 8px; cursor: pointer;">
          Cancelar Solicitação
        </button>
      </div>
    `;
    document.body.appendChild(modal);
  } else {
    const textEl = document.getElementById('pending-approval-text');
    if (textEl) textEl.innerHTML = `Uma solicitação de acesso foi enviada para <strong>${targetName}</strong>. O usuário remoto precisa clicar em <strong>Aceitar</strong> para liberar a tela.`;
    modal.style.display = 'flex';
  }
}

function hidePendingApprovalModal() {
  const modal = document.getElementById('pending-approval-modal');
  if (modal) modal.style.display = 'none';
}

function cancelPendingApproval() {
  hidePendingApprovalModal();
  if (signalingWS && signalingWS.readyState === WebSocket.OPEN && currentTargetId) {
    signalingWS.send(JSON.stringify({
      action: 'close',
      id: currentClientSessionId,
      targetId: currentTargetId,
      message: 'Operador cancelou o pedido de conexão.'
    }));
  }
  closeViewer();
  resetConnectButton();
}

async function connectToRemote(e) {
  if (e) e.preventDefault();
  getAppAudioContext();
  const rawTargetId = document.getElementById('target-id').value.replace(/\D/g, '');
  const targetPwd = document.getElementById('target-pwd').value;

  if (!rawTargetId) {
    await showModalAlert('Campo Obrigatório', 'Por favor, informe o ID do computador remoto.', '⚠️');
    return;
  }

  // Prevenção contra auto-conexão (loop infinito de cursor e vídeo)
  const myIdClean = (myHostInfo.id || '').replace(/\D/g, '');
  if (myIdClean && rawTargetId === myIdClean) {
    await showModalAlert(
      'Auto-Conexão Não Permitida',
      'Você não pode iniciar uma sessão de controle remoto para o seu próprio computador. O acesso a si mesmo gera um loop infinito de cursor e vídeo entre as telas.',
      '🚫'
    );
    return;
  }

  currentTargetId = rawTargetId;
  const btn = document.getElementById('btn-connect');
  btn.disabled = true;
  btn.innerHTML = '<span>⏳ Conectando...</span>';

  saveRecentConnection(rawTargetId, targetPwd);
  currentClientSessionId = 'c_' + Math.random().toString(36).substring(2, 9);

  if (!signalingWS || signalingWS.readyState !== WebSocket.OPEN) {
    connectSignaling();
    await new Promise(r => setTimeout(r, 800));
  }

  // 1. Send authentication request with alias and host ID
  if (signalingWS && signalingWS.readyState === WebSocket.OPEN) {
    signalingWS.send(JSON.stringify({
      action: 'connect',
      id: currentClientSessionId,
      targetId: rawTargetId,
      password: targetPwd,
      alias: (myHostInfo.alias || 'Meu PC') + ' (Controlador)',
      host_id: myHostInfo.id
    }));
  }

  // 2. Setup WebRTC Peer Connection
  const config = {
    iceServers: [
      { urls: 'stun:stun.l.google.com:19302' },
      { urls: 'stun:stun1.l.google.com:19302' },
      { urls: 'stun:stun2.l.google.com:19302' },
      { urls: 'stun:stun3.l.google.com:19302' },
      { urls: 'stun:stun4.l.google.com:19302' },
      { urls: 'stun:stun.cloudflare.com:3478' },
      { urls: 'stun:global.stun.twilio.com:3478' },
      { urls: 'stun:stun.nextcloud.com:443' },
      { urls: 'stun:stun.matrix.org:3478' },
      { urls: 'stun:stun.voip.blackberry.com:3478' }
    ]
  };

  peerConnection = new RTCPeerConnection(config);
  inputChannel = peerConnection.createDataChannel('input', { ordered: true });
  videoChannel = peerConnection.createDataChannel('video', { ordered: false, maxPacketLifeTime: 300 });
  audioChannel = peerConnection.createDataChannel('audio', { ordered: false, maxPacketLifeTime: 200 });
  audioChannel.binaryType = 'arraybuffer';
  audioChannel.onmessage = (event) => {
    handleRemoteAudioData(event.data);
  };

  peerConnection.oniceconnectionstatechange = () => {
    console.log('[WebRTC] ICE Connection State:', peerConnection.iceConnectionState);
    if (peerConnection.iceConnectionState === 'connected') {
      const latEl = document.getElementById('stat-latency');
      if (latEl) {
        latEl.innerText = `⚡ P2P Ativo`;
        latEl.style.color = '#4ade80';
      }
    }
  };

  peerConnection.onconnectionstatechange = () => {
    console.log('[WebRTC] Connection State:', peerConnection.connectionState);
    if (peerConnection.connectionState === 'connected') {
      const badgeEl = document.getElementById('hud-status-badge');
      if (badgeEl) badgeEl.innerHTML = `<span class="hud-dot"></span> P2P Direto (Zero Nuvem)`;
      const latEl = document.getElementById('stat-latency');
      if (latEl) {
        latEl.innerText = `⚡ P2P Ativo`;
        latEl.style.color = '#4ade80';
      }
    } else if (peerConnection.connectionState === 'failed' || peerConnection.connectionState === 'disconnected') {
      console.log('[WebRTC] Conexão P2P encerrada.');
    }
  };

  setupDataChannels(rawTargetId);

  peerConnection.onicecandidate = (event) => {
    if (event.candidate && signalingWS && signalingWS.readyState === WebSocket.OPEN) {
      signalingWS.send(JSON.stringify({
        action: 'candidate',
        id: currentClientSessionId,
        targetId: rawTargetId,
        candidate: event.candidate.toJSON()
      }));
    }
  };
}

async function sendClientWebRTCOffer() {
  if (!peerConnection) return;
  try {
    const offer = await peerConnection.createOffer();
    await peerConnection.setLocalDescription(offer);

    if (signalingWS && signalingWS.readyState === WebSocket.OPEN) {
      signalingWS.send(JSON.stringify({
        action: 'offer',
        id: currentClientSessionId,
        targetId: currentTargetId,
        sdp: offer.sdp
      }));
    }
  } catch (err) {
    console.warn('WebRTC offer error:', err);
  }
}

function setupDataChannels(targetId) {
  inputChannel.onopen = () => {
    console.log('[Client] WebRTC P2P DataChannel Aberto!');
    openViewer();
    startPingLoop();
  };

  inputChannel.onclose = () => {
    console.log('[Client] Input DataChannel fechado. Controles ativos via Nuvem Relay.');
  };

  inputChannel.onmessage = (event) => {
    try {
      const msg = JSON.parse(event.data);
      if (msg.t === 'pong') {
        const rtt = Math.max(1, Math.round(performance.now() - msg.ts));
        updateAppLatency(rtt);
        const badgeEl = document.getElementById('hud-status-badge');
        if (badgeEl) badgeEl.innerHTML = `<span class="hud-dot"></span> P2P Direct`;
      } else if (msg.t === 'chat') {
        appendChatMessage('Remoto', msg.text);
      } else if (msg.t === 'init_info' && msg.mon) {
        updateViewerMonitors(msg.mon, msg.active_mon);
      } else if (msg.t === 'clip_sync' && msg.text) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(msg.text).catch(() => {});
        }
      } else if (msg.t === 'cursor' && msg.cmd) {
        currentRemoteCursor = msg.cmd;
        if (!isObserverMode && canvas) {
          canvas.style.cursor = currentRemoteCursor;
        }
      } else if (msg.t === 'close' && msg.cmd === 'session_timeout') {
        handleSessionTimeout(msg.text);
      } else if (msg.t === 'close' || (msg.t === 'sys_cmd' && msg.cmd === 'close')) {
        closeViewer();
        showModalAlert('Sessão Encerrada', msg.text || 'A sessão remota foi encerrada pelo computador remoto.', 'ℹ️');
      } else if (msg.t === 'fs_list_resp' || msg.t === 'fs_drives') {
        handleFSListResponse(msg);
      } else if (msg.t === 'fs_op_result') {
        handleFSOpResult(msg);
      } else if (msg.t === 'file_start') {
        handleIncomingFileStart(msg);
      } else if (msg.t === 'file_chunk') {
        handleIncomingFileChunk(msg);
      } else if (msg.t === 'file_end') {
        handleIncomingFileEnd(msg);
      }
    } catch (e) {}
  };

  videoChannel.binaryType = 'arraybuffer';
  videoChannel.onmessage = async (event) => {
    handleVideoPacket(event.data);
  };
}

let frameAssembly = null;

function handleVideoPacket(data) {
  if (!isConnected || isFileManagerOnlyMode) return;
  if (data instanceof ArrayBuffer) {
    bytesReceived += data.byteLength;
    totalSessionBytes += data.byteLength;
    if (data.byteLength < 8) return;
    const view = new DataView(data);
    const frameId = view.getUint32(0);
    const chunkIdx = view.getUint16(4);
    const totalChunks = view.getUint16(6);
    const chunkData = new Uint8Array(data, 8);

    if (totalChunks <= 1) {
      renderRawBlob(new Blob([chunkData], { type: 'image/jpeg' }));
      return;
    }

    if (!frameAssembly || frameAssembly.id !== frameId) {
      frameAssembly = { id: frameId, total: totalChunks, count: 0, chunks: new Array(totalChunks) };
    }
    if (!frameAssembly.chunks[chunkIdx]) {
      frameAssembly.chunks[chunkIdx] = chunkData;
      frameAssembly.count++;
    }
    if (frameAssembly.count === totalChunks) {
      const blob = new Blob(frameAssembly.chunks, { type: 'image/jpeg' });
      frameAssembly = null;
      renderRawBlob(blob);
    }
  } else if (data instanceof Blob) {
    bytesReceived += data.size;
    totalSessionBytes += data.size;
    renderRawBlob(data);
  }
}

let isRenderingFrame = false;
let pendingBlob = null;

function renderBase64Frame(b64) {
  if (!isConnected) return;

  frameCount++;
  const now = performance.now();
  if (now - lastFpsTime >= 1000) {
    const fpsEl = document.getElementById('stat-fps');
    if (fpsEl) fpsEl.innerText = `🎥 ${frameCount} FPS`;
    const kbps = bytesReceived / 1024;
    const bwEl = document.getElementById('stat-bandwidth');
    if (bwEl) {
      bwEl.innerText = kbps >= 1024 ? `📊 ${(kbps / 1024).toFixed(1)} MB/s` : `📊 ${Math.round(kbps)} KB/s`;
    }
    bytesReceived = 0;
    frameCount = 0;
    lastFpsTime = now;
  }

  const img = new Image();
  img.onload = () => {
    if (!isConnected) return;
    if (canvas.width !== img.width || canvas.height !== img.height) {
      canvas.width = img.width;
      canvas.height = img.height;
    }
    ctx.drawImage(img, 0, 0);
  };
  img.src = 'data:image/jpeg;base64,' + b64;
}

let frameSafetyTimer = null;

function renderRawBlob(blobData) {
  if (!isConnected) return;

  frameCount++;
  const now = performance.now();
  if (now - lastFpsTime >= 1000) {
    const fpsEl = document.getElementById('stat-fps');
    if (fpsEl) fpsEl.innerText = `🎥 ${frameCount} FPS`;
    const kbps = bytesReceived / 1024;
    const bwEl = document.getElementById('stat-bandwidth');
    if (bwEl) {
      bwEl.innerText = kbps >= 1024 ? `📊 ${(kbps / 1024).toFixed(1)} MB/s` : `📊 ${Math.round(kbps)} KB/s`;
    }
    bytesReceived = 0;
    frameCount = 0;
    lastFpsTime = now;
  }

  if (isRenderingFrame) {
    pendingBlob = blobData;
    return;
  }

  isRenderingFrame = true;
  if (frameSafetyTimer) clearTimeout(frameSafetyTimer);
  frameSafetyTimer = setTimeout(() => {
    isRenderingFrame = false;
    if (pendingBlob) {
      const next = pendingBlob;
      pendingBlob = null;
      renderRawBlob(next);
    }
  }, 150);

  const blob = (blobData instanceof Blob) ? blobData : new Blob([blobData], { type: 'image/jpeg' });
  
  if (window.createImageBitmap) {
    createImageBitmap(blob).then((imgBitmap) => {
      if (frameSafetyTimer) clearTimeout(frameSafetyTimer);
      if (canvas.width !== imgBitmap.width || canvas.height !== imgBitmap.height) {
        canvas.width = imgBitmap.width;
        canvas.height = imgBitmap.height;
      }
      ctx.drawImage(imgBitmap, 0, 0);
      imgBitmap.close();
      isRenderingFrame = false;
      if (pendingBlob) {
        const next = pendingBlob;
        pendingBlob = null;
        renderRawBlob(next);
      }
    }).catch(() => {
      fallbackRenderImage(blob);
    });
  } else {
    fallbackRenderImage(blob);
  }
}

function fallbackRenderImage(blob) {
  const img = new Image();
  const url = URL.createObjectURL(blob);
  img.onload = () => {
    if (frameSafetyTimer) clearTimeout(frameSafetyTimer);
    if (canvas.width !== img.width || canvas.height !== img.height) {
      canvas.width = img.width;
      canvas.height = img.height;
    }
    ctx.drawImage(img, 0, 0);
    URL.revokeObjectURL(url);
    isRenderingFrame = false;
    if (pendingBlob) {
      const next = pendingBlob;
      pendingBlob = null;
      renderRawBlob(next);
    }
  };
  img.onerror = () => {
    if (frameSafetyTimer) clearTimeout(frameSafetyTimer);
    URL.revokeObjectURL(url);
    isRenderingFrame = false;
  };
  img.src = url;
}

function sendControl(ctrlObj) {
  if (!isConnected) return;

  // In Observer mode, block mouse and keyboard control events
  if (isObserverMode && ctrlObj && (ctrlObj.t === 'm' || ctrlObj.t === 'md' || ctrlObj.t === 'mu' || ctrlObj.t === 'w' || ctrlObj.t === 'kd' || ctrlObj.t === 'ku')) {
    return;
  }

  if (ctrlObj && ctrlObj.t !== 'ping') {
    recordUserActivity();
  }

  // Send over WebRTC DataChannel if open (Direct, 0 Server Load, Ultra-low Latency)
  if (inputChannel && inputChannel.readyState === 'open') {
    inputChannel.send(JSON.stringify(ctrlObj));
    return;
  }

  // Strictly prevent sending pings or continuous heartbeats over WebSocket fallback (0 Server Bandwidth)
  if (ctrlObj.t === 'ping') return;

  // Fallback: Send over WebSocket Relay if WebRTC DataChannel is not open
  if (signalingWS && signalingWS.readyState === WebSocket.OPEN && currentTargetId) {
    signalingWS.send(JSON.stringify({
      action: 'data',
      id: currentClientSessionId,
      targetId: currentTargetId,
      payload: JSON.stringify(ctrlObj)
    }));
  }
}

function updateAppLatency(rtt) {
  const latEl = document.getElementById('stat-latency');
  if (!latEl) return;
  let badge = '🟢';
  let title = 'Qualidade Excelente';
  if (rtt < 50) {
    latEl.style.color = '#4ade80';
    badge = '🟢';
    title = 'Qualidade Excelente (< 50ms)';
  } else if (rtt <= 120) {
    latEl.style.color = '#fbbf24';
    badge = '🟡';
    title = 'Qualidade Moderada (50-120ms)';
  } else {
    latEl.style.color = '#f87171';
    badge = '🔴';
    title = 'Conexão Lenta (> 120ms)';
  }
  latEl.innerText = `${badge} ${rtt} ms`;
  latEl.title = title;
}

function startPingLoop() {
  if (pingIntervalTimer) clearInterval(pingIntervalTimer);
  pingIntervalTimer = setInterval(() => {
    lastPingTime = performance.now();
    sendControl({ t: 'ping', ts: lastPingTime });
  }, 1200);
}

function startSessionStatsLoop() {
  if (sessionStatsTimer) clearInterval(sessionStatsTimer);
  sessionStatsTimer = setInterval(() => {
    if (!isConnected) return;

    // 1. Update session duration timer in HUD (mm:ss or hh:mm:ss)
    const elapsedSec = Math.floor((Date.now() - sessionStartTime) / 1000);
    const hrs = Math.floor(elapsedSec / 3600);
    const mins = Math.floor((elapsedSec % 3600) / 60);
    const secs = elapsedSec % 60;
    const timeFormatted = (hrs > 0 ? String(hrs).padStart(2, '0') + ':' : '') +
                          String(mins).padStart(2, '0') + ':' +
                          String(secs).padStart(2, '0');
    const timerEl = document.getElementById('stat-session-time');
    if (timerEl) timerEl.innerText = `⏱️ ${timeFormatted}`;

    // 2. Check user inactivity (applied only if NOT direct P2P)
    const isDirectP2P = (inputChannel && inputChannel.readyState === 'open');
    const banner = document.getElementById('inactivity-warning-banner');
    if (isDirectP2P) {
      if (banner && banner.style.display !== 'none') banner.style.display = 'none';
      return;
    }

    const idleSec = Math.floor((Date.now() - lastUserActivity) / 1000);
    const countdownEl = document.getElementById('inactivity-countdown-text');

    if (idleSec >= 90 && idleSec < 120) {
      const remaining = 120 - idleSec;
      if (banner) banner.style.display = 'flex';
      if (countdownEl) {
        countdownEl.innerText = `Desconectando sessão em relay em ${remaining}s para economizar banda (mova o mouse para continuar)`;
      }
    } else if (idleSec < 90) {
      if (banner && banner.style.display !== 'none') {
        banner.style.display = 'none';
      }
    } else if (idleSec >= 120) {
      if (banner) banner.style.display = 'none';
      closeViewer();
      showModalAlert('Sessão Encerrada por Inatividade', 'A sessão remota em relay foi desconectada automaticamente após 2 minutos de inatividade para economizar banda do servidor.', '⏱️');
    }
  }, 1000);
}

function openViewer() {
  isConnected = true;
  getAppAudioContext();
  sessionStartTime = Date.now();
  lastUserActivity = Date.now();
  viewerContainer.style.display = 'flex';
  resetConnectButton();
  startPingLoop();
  startSessionStatsLoop();
  const badgeEl = document.getElementById('hud-status-badge');
  if (badgeEl) badgeEl.innerHTML = `<span class="hud-dot"></span> P2P Direto (Zero Nuvem)`;
  if (isFileManagerOnlyMode) {
    openFileManagerModal();
  }
  const dock = document.getElementById('viewer-toolbar');
  if (dock) {
    dock.classList.add('dock-visible');
    setTimeout(() => {
      if (dock && !dock.matches(':hover') && !dock.matches(':focus-within')) {
        dock.classList.remove('dock-visible');
      }
    }, 3500);
  }
}

function closeViewer() {
  if (!isConnected && viewerContainer.style.display === 'none') return;
  isConnected = false;
  isFileManagerOnlyMode = false;
  releaseAllViewerKeys();
  nextRemoteAudioPlayTime = 0;
  viewerContainer.style.display = 'none';
  if (pingIntervalTimer) {
    clearInterval(pingIntervalTimer);
    pingIntervalTimer = null;
  }
  if (sessionStatsTimer) {
    clearInterval(sessionStatsTimer);
    sessionStatsTimer = null;
  }
  const banner = document.getElementById('inactivity-warning-banner');
  if (banner) banner.style.display = 'none';

  // 1. Send close packet over input DataChannel first
  if (inputChannel && inputChannel.readyState === 'open') {
    try {
      inputChannel.send(JSON.stringify({ t: 'sys_cmd', cmd: 'close' }));
    } catch(e) {}
  }

  // 2. Send close action over Signaling WS
  if (signalingWS && signalingWS.readyState === WebSocket.OPEN && currentTargetId) {
    signalingWS.send(JSON.stringify({
      action: 'close',
      id: currentClientSessionId,
      targetId: currentTargetId
    }));
  }

  // 3. Close WebRTC channels & peer connection
  if (inputChannel) {
    try { inputChannel.close(); } catch(e) {}
    inputChannel = null;
  }
  if (videoChannel) {
    try { videoChannel.close(); } catch(e) {}
    videoChannel = null;
  }
  if (peerConnection) {
    try { peerConnection.close(); } catch(e) {}
    peerConnection = null;
  }

  if (document.fullscreenElement) {
    document.exitFullscreen().catch(() => {});
  }
  // Clear canvas
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  bytesReceived = 0;
  totalSessionBytes = 0;
  // Reset observer mode and cursor
  isObserverMode = false;
  currentRemoteCursor = 'default';
  const obsBtn = document.getElementById('btn-toggle-observer');
  if (obsBtn) obsBtn.classList.remove('active');
  const obsIcon = document.getElementById('observer-mode-icon');
  if (obsIcon) obsIcon.innerText = '🖱️';
  const obsLabel = document.getElementById('observer-mode-label');
  if (obsLabel) obsLabel.innerText = 'Controlando';
  if (canvas) canvas.style.cursor = 'default';

  // Reset curtain and autolock
  isCurtainActive = false;
  const curtBtn = document.getElementById('btn-toggle-curtain');
  if (curtBtn) curtBtn.classList.remove('active');

  isAutoLockActive = false;
  const autoLockBtn = document.getElementById('btn-toggle-autolock');
  if (autoLockBtn) autoLockBtn.classList.remove('active');
  const autoLockIcon = document.getElementById('autolock-toggle-icon');
  if (autoLockIcon) autoLockIcon.innerText = '🔓';

  // Reset scale
  isScale1to1 = false;
  const wrapper = document.getElementById('canvas-wrapper');
  if (wrapper) wrapper.classList.remove('scale-1-1');
  const scaleLabel = document.getElementById('scale-mode-label');
  if (scaleLabel) scaleLabel.innerText = 'Ajustar';

  // Switch back to client view tab
  switchTab('client');
  resetConnectButton();
  fetchSessionStatus();
}

function resetConnectButton() {
  const btn = document.getElementById('btn-connect');
  btn.disabled = false;
  btn.innerHTML = '<span>🚀 Conectar e Assumir Controle</span>';
}

function toggleFullscreen() {
  if (!document.fullscreenElement) {
    viewerContainer.requestFullscreen().catch(() => {});
  } else {
    document.exitFullscreen().catch(() => {});
  }
}

function switchRemoteMonitor(monitorIdx) {
  sendControl({ t: 'mon_switch', mon: parseInt(monitorIdx) });
}

function setViewerQuality(mode) {
  if (mode === 'speed') {
    sendControl({ t: 'cfg', q: 45, fps: 60 });
  } else if (mode === 'balanced') {
    sendControl({ t: 'cfg', q: 55, fps: 30 });
  } else if (mode === 'hd') {
    sendControl({ t: 'cfg', q: 70, fps: 30 });
  }
}

async function openClipboardModal() {
  const text = await showModalPrompt('Colar Texto no Remoto', 'Digite ou cole o texto que deseja digitar na máquina remota:', '', '📋', 'Digitar Texto');
  if (text !== null && text.length > 0) {
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      sendControl({ t: 'kd', k: ch, c: 'Key' + ch.toUpperCase(), kc: ch.charCodeAt(0) });
      sendControl({ t: 'ku', k: ch, c: 'Key' + ch.toUpperCase(), kc: ch.charCodeAt(0) });
    }
    await showModalAlert('Texto Enviado', 'Texto enviado e digitado no computador remoto!', '✅');
  }
}

function toggleChatDrawer() {
  openExternalChat();
  const drawer = document.getElementById('chat-drawer');
  if (!drawer) return;
  const isOpening = drawer.style.display !== 'flex';
  drawer.style.display = isOpening ? 'flex' : 'none';
  if (isOpening) {
    const input = document.getElementById('chat-input');
    if (input) {
      setTimeout(() => {
        input.focus();
        input.select();
      }, 50);
      setTimeout(() => {
        input.focus();
      }, 150);
    }
  }
}

function sendChatMessage(e) {
  if (e) e.preventDefault();
  const input = document.getElementById('chat-input');
  const text = input.value.trim();
  if (!text) return;

  sendControl({ t: 'chat', text: text });
  appendChatMessage('Você', text);
  input.value = '';
}

function appendChatMessage(sender, text) {
  const container = document.getElementById('chat-messages');
  const isMe = sender === 'Você';
  if (container) {
    const msgEl = document.createElement('div');
    msgEl.style.alignSelf = isMe ? 'flex-end' : 'flex-start';
    msgEl.style.background = isMe ? 'rgba(59, 130, 246, 0.4)' : 'rgba(255, 255, 255, 0.1)';
    msgEl.style.padding = '0.4rem 0.75rem';
    msgEl.style.borderRadius = '8px';
    msgEl.style.maxWidth = '85%';
    msgEl.innerHTML = `<strong style="color: ${isMe ? '#93c5fd' : '#86efac'}; font-size: 0.75rem;">${sender}</strong><div style="margin-top: 0.15rem;">${text}</div>`;
    container.appendChild(msgEl);
    container.scrollTop = container.scrollHeight;
  }

  // Notificar popup externo via BroadcastChannel
  if (chatBroadcast) {
    try {
      chatBroadcast.postMessage({ action: 'receive', sender: sender, text: text });
    } catch (e) {}
  }

  const drawer = document.getElementById('chat-drawer');
  if (drawer && drawer.style.display === 'none') {
    drawer.style.display = 'flex';
  }

  if (!isMe) {
    openExternalChat();
    showChatToast(sender, text);
  }
}


function setupCanvasEvents() {
  canvas.addEventListener('contextmenu', (e) => e.preventDefault());

  canvas.addEventListener('mousemove', (e) => {
    if (!isConnected || isObserverMode) return;
    const coords = getCanvasCoords(e);
    sendControl({ t: 'm', x: coords.x, y: coords.y });
  });

  canvas.addEventListener('mousedown', (e) => {
    getAppAudioContext();
    if (!isConnected || isObserverMode) return;
    isMouseDown = true;
    const coords = getCanvasCoords(e);
    sendControl({ t: 'm', x: coords.x, y: coords.y });
    sendControl({ t: 'md', b: e.button });
  });

  window.addEventListener('mouseup', (e) => {
    if (!isConnected || isObserverMode || !isMouseDown) return;
    isMouseDown = false;
    sendControl({ t: 'mu', b: e.button });
  });

  canvas.addEventListener('wheel', (e) => {
    if (!isConnected || isObserverMode) return;
    e.preventDefault();
    sendControl({ t: 'w', dy: e.deltaY > 0 ? -120 : 120 });
  }, { passive: false });
}

let pressedKeyCodes = new Set();
async function requestAppKeyboardLock() {
  if (navigator.keyboard && navigator.keyboard.lock) {
    try {
      await navigator.keyboard.lock();
    } catch (_) {
      try {
        await navigator.keyboard.lock(['MetaLeft', 'MetaRight', 'AltLeft', 'AltRight', 'Tab', 'Escape', 'KeyD', 'KeyE', 'KeyR', 'F4']);
      } catch (__) {}
    }
  }
}

function releaseAllViewerKeys() {
  if (pressedKeyCodes.size > 0) {
    for (const code of pressedKeyCodes) {
      sendControl({ t: 'ku', k: code, c: code, kc: 0 });
    }
    pressedKeyCodes.clear();
  }
  sendControl({ t: 'sys_cmd', cmd: 'release_keys' });
}

function setupKeyboardEvents() {
  // Liberação automática de teclas presas ao perder foco da janela
  window.addEventListener('blur', () => {
    if (isConnected) {
      releaseAllViewerKeys();
    }
  });

  window.addEventListener('focus', () => {
    if (isConnected) {
      requestAppKeyboardLock();
    }
  });

  // Emergency Escape Hotkey (Shift+Escape ou Ctrl+Shift+Q) para desconexão imediata e liberação do cursor local
  window.addEventListener('keydown', (e) => {
    if (isConnected && ((e.shiftKey && e.key === 'Escape') || (e.ctrlKey && e.shiftKey && (e.key === 'q' || e.key === 'Q' || e.code === 'KeyQ')))) {
      e.preventDefault();
      e.stopPropagation();
      releaseAllViewerKeys();
      closeViewer();
      return;
    }
  }, true);

  window.addEventListener('keydown', (e) => {
    if (!isConnected || isObserverMode || e.key === 'F12') return;
    if (document.activeElement && (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'TEXTAREA')) return;

    if (e.key === 'Dead') {
      return; // Allow browser to compose dead keys (accents: ~, ^, ´, `) with the next character
    }

    // Allow Ctrl+V to trigger the native 'paste' event so local clipboard text is synced & pasted remotely
    if (e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey && (e.key === 'v' || e.key === 'V' || e.code === 'KeyV')) {
      return;
    }

    pressedKeyCodes.add(e.code || e.key);

    // Intercept Ctrl+Alt+M to cycle remote monitors
    if (e.ctrlKey && e.altKey && (e.key === 'm' || e.key === 'M' || e.code === 'KeyM')) {
      e.preventDefault();
      const sel = document.getElementById('viewer-monitor-select');
      if (sel && sel.options.length > 1) {
        let cur = parseInt(sel.value) || 0;
        let total = sel.options.length - 1; // excluding Ambas
        let next = cur === -1 ? 0 : (cur < total - 1 ? cur + 1 : -1);
        sel.value = next;
        switchRemoteMonitor(next);
      }
      return;
    }

    // Intercept Alt+F4 to prevent closing operator's desktop window
    if (e.altKey && (e.key === 'F4' || e.keyCode === 115)) {
      e.preventDefault();
      e.stopPropagation();
      releaseAllViewerKeys();
      sendSystemAction('alt_f4');
      return;
    }

    // Intercept Alt+Tab if captured
    if (e.altKey && (e.key === 'Tab' || e.keyCode === 9)) {
      e.preventDefault();
      e.stopPropagation();
      releaseAllViewerKeys();
      sendSystemAction('alt_tab');
      return;
    }

    // Intercept Win+D / Meta+D
    if ((e.metaKey || e.key === 'Meta') && (e.key === 'd' || e.key === 'D' || e.keyCode === 68)) {
      e.preventDefault();
      e.stopPropagation();
      releaseAllViewerKeys();
      sendSystemAction('desktop');
      return;
    }

    if (e.key === 'Meta' || e.code === 'MetaLeft' || e.code === 'MetaRight' || e.code === 'OSLeft' || e.code === 'OSRight') {
      e.preventDefault();
      e.stopPropagation();
    }

    e.preventDefault();
    sendControl({
      t: 'kd',
      k: e.key,
      c: e.code,
      kc: e.keyCode,
      alt: e.altKey,
      ctrl: e.ctrlKey,
      shift: e.shiftKey,
      meta: e.metaKey
    });
  }, true);

  window.addEventListener('keyup', (e) => {
    if (!isConnected || isObserverMode || e.key === 'F12') return;
    if (document.activeElement && (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'TEXTAREA')) return;
    if (e.key === 'Dead') {
      return;
    }
    if (e.key === 'Meta' || e.code === 'MetaLeft' || e.code === 'MetaRight' || e.code === 'OSLeft' || e.code === 'OSRight') {
      e.preventDefault();
      e.stopPropagation();
    }
    pressedKeyCodes.delete(e.code || e.key);
    e.preventDefault();
    sendControl({
      t: 'ku',
      k: e.key,
      c: e.code,
      kc: e.keyCode,
      alt: e.altKey,
      ctrl: e.ctrlKey,
      shift: e.shiftKey,
      meta: e.metaKey
    });
  }, true);
}

function sendSpecialKey(type) {
  if (!isConnected) return;

  if (type === 'ctrl_alt_del') {
    sendControl({ t: 'kd', k: 'Control', c: 'ControlLeft', kc: 17 });
    sendControl({ t: 'kd', k: 'Alt', c: 'AltLeft', kc: 18 });
    sendControl({ t: 'kd', k: 'Delete', c: 'Delete', kc: 46 });
    setTimeout(() => {
      sendControl({ t: 'ku', k: 'Delete', c: 'Delete', kc: 46 });
      sendControl({ t: 'ku', k: 'Alt', c: 'AltLeft', kc: 18 });
      sendControl({ t: 'ku', k: 'Control', c: 'ControlLeft', kc: 17 });
    }, 120);
  } else if (type === 'task_manager') {
    sendControl({ t: 'kd', k: 'Control', c: 'ControlLeft', kc: 17 });
    sendControl({ t: 'kd', k: 'Shift', c: 'ShiftLeft', kc: 16 });
    sendControl({ t: 'kd', k: 'Escape', c: 'Escape', kc: 27 });
    setTimeout(() => {
      sendControl({ t: 'ku', k: 'Escape', c: 'Escape', kc: 27 });
      sendControl({ t: 'ku', k: 'Shift', c: 'ShiftLeft', kc: 16 });
      sendControl({ t: 'ku', k: 'Control', c: 'ControlLeft', kc: 17 });
    }, 120);
  } else if (type === 'win_d') {
    sendControl({ t: 'kd', k: 'Meta', c: 'MetaLeft', kc: 91 });
    sendControl({ t: 'kd', k: 'd', c: 'KeyD', kc: 68 });
    setTimeout(() => {
      sendControl({ t: 'ku', k: 'd', c: 'KeyD', kc: 68 });
      sendControl({ t: 'ku', k: 'Meta', c: 'MetaLeft', kc: 91 });
    }, 120);
  } else if (type === 'alt_tab') {
    sendControl({ t: 'kd', k: 'Alt', c: 'AltLeft', kc: 18 });
    sendControl({ t: 'kd', k: 'Tab', c: 'Tab', kc: 9 });
    setTimeout(() => {
      sendControl({ t: 'ku', k: 'Tab', c: 'Tab', kc: 9 });
      sendControl({ t: 'ku', k: 'Alt', c: 'AltLeft', kc: 18 });
    }, 120);
  } else if (type === 'win_l') {
    sendControl({ t: 'kd', k: 'Meta', c: 'MetaLeft', kc: 91 });
    sendControl({ t: 'kd', k: 'l', c: 'KeyL', kc: 76 });
    setTimeout(() => {
      sendControl({ t: 'ku', k: 'l', c: 'KeyL', kc: 76 });
      sendControl({ t: 'ku', k: 'Meta', c: 'MetaLeft', kc: 91 });
    }, 120);
  }
}

// Saved Connections with Passwords and WoL (1-Click Reconnect & Wake-on-LAN)
function loadRecentConnections() {
  const raw = localStorage.getItem('ra_saved_devices');
  let list = raw ? JSON.parse(raw) : [];
  const container = document.getElementById('recent-list');

  if (list.length === 0) {
    container.innerHTML = '<span style="font-size: 0.85rem; color: var(--text-muted);">Nenhum computador salvo ainda.</span>';
    return;
  }

  // Ordena garantindo favoritos no topo
  list.sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0));

  container.innerHTML = '';
  list.forEach((item, idx) => {
    const chip = document.createElement('div');
    chip.className = 'recent-chip';
    const isFav = !!item.pinned;
    if (isFav) {
      chip.style.borderColor = 'rgba(245, 158, 11, 0.45)';
      chip.style.background = 'linear-gradient(135deg, rgba(245, 158, 11, 0.08) 0%, rgba(255, 255, 255, 0.03) 100%)';
    }

    const label = item.alias ? `${item.alias} (${formatID(item.id)})` : formatID(item.id);
    const pinIcon = isFav ? '⭐' : '☆';
    const pinTitle = isFav ? 'Desafixar dos Favoritos' : 'Fixar nos Favoritos';
    
    let wolHtml = '';
    if (item.mac) {
      wolHtml = `<button class="btn-wol-mini" onclick="event.stopPropagation(); triggerLocalWoL('${item.mac}', '${item.alias || item.id}')" title="Enviar Wake-on-LAN (Ligar este computador à distância)" style="background: rgba(245, 158, 11, 0.2); border: 1px solid rgba(245, 158, 11, 0.4); color: #fcd34d; padding: 0.2rem 0.5rem; border-radius: 6px; font-size: 0.75rem; cursor: pointer; margin-left: 0.35rem; font-weight: 700;">⚡ Ligar (WoL)</button>`;
    } else {
      wolHtml = `<button class="btn-wol-mini" onclick="event.stopPropagation(); promptSetDeviceMAC(${idx})" title="Cadastrar MAC Address para Wake-on-LAN" style="background: rgba(255, 255, 255, 0.06); border: 1px solid rgba(255, 255, 255, 0.12); color: var(--text-muted); padding: 0.2rem 0.4rem; border-radius: 6px; font-size: 0.7rem; cursor: pointer; margin-left: 0.35rem;">+ WoL</button>`;
    }

    chip.innerHTML = `
      <div style="display: flex; align-items: center; gap: 0.4rem; flex-wrap: wrap;">
        <span onclick="event.stopPropagation(); toggleRecentPin(${idx})" title="${pinTitle}" style="cursor: pointer; font-size: 0.85rem; color: ${isFav ? '#f59e0b' : '#94a3b8'};">${pinIcon}</span>
        <span>💻 <strong>${label}</strong></span>
        ${wolHtml}
        <span class="btn-connect-chip" style="font-size: 0.75rem; background: rgba(59,130,246,0.3); padding: 0.2rem 0.5rem; border-radius: 6px; cursor: pointer; font-weight: 700; color: #93c5fd;">🚀 Conectar</span>
        <span class="btn-remove-recent" title="Remover dos Recentes" style="margin-left: 0.3rem; opacity: 0.6; cursor: pointer; padding: 0.1rem 0.3rem;">✕</span>
      </div>
    `;
    
    chip.querySelector('.btn-connect-chip').onclick = async (e) => {
      e.stopPropagation();
      document.getElementById('target-id').value = formatID(item.id);
      let pwd = item.password || '';
      if (!pwd) {
        pwd = await showModalPrompt(
          'Senha de Acesso',
          `Digite a senha de acesso para o computador ${item.alias ? item.alias + ' (' + formatID(item.id) + ')' : formatID(item.id)}:`,
          '',
          '🔑',
          'Conectar',
          'Cancelar'
        );
        if (!pwd) return;
      }
      document.getElementById('target-pwd').value = pwd;
      connectToRemote();
    };

    chip.querySelector('.btn-remove-recent').onclick = (e) => {
      e.stopPropagation();
      removeRecentConnection(idx);
    };

    chip.onclick = async () => {
      document.getElementById('target-id').value = formatID(item.id);
      let pwd = item.password || '';
      if (!pwd) {
        pwd = await showModalPrompt(
          'Senha de Acesso',
          `Digite a senha de acesso para o computador ${item.alias ? item.alias + ' (' + formatID(item.id) + ')' : formatID(item.id)}:`,
          '',
          '🔑',
          'Conectar',
          'Cancelar'
        );
        if (!pwd) return;
      }
      document.getElementById('target-pwd').value = pwd;
      connectToRemote();
    };
    container.appendChild(chip);
  });
}

function toggleRecentPin(idx) {
  let list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
  if (!list[idx]) return;
  list[idx].pinned = !list[idx].pinned;
  list.sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0));
  localStorage.setItem('ra_saved_devices', JSON.stringify(list));
  loadRecentConnections();
}

async function triggerLocalWoL(mac, name) {
  if (!mac) return;
  try {
    const res = await fetch('/api/send-wol', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mac: mac })
    });
    const data = await res.json();
    if (data.status === 'ok') {
      await showModalAlert('Wake-on-LAN', `⚡ Pacote Magic Packet Wake-on-LAN disparado para ${name} (${mac})!\n\nSe a placa-mãe/BIOS estiver com WoL ativado, o computador irá ligar agora.`, '⚡');
    } else {
      await showModalAlert('Falha no WoL', 'Falha ao enviar pacote WoL: ' + (data.message || 'Erro desconhecido'), '❌');
    }
  } catch (err) {
    await showModalAlert('Erro', 'Erro de comunicação ao enviar Wake-on-LAN.', '❌');
  }
}

async function promptSetDeviceMAC(idx) {
  let list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
  if (!list[idx]) return;
  const current = list[idx].mac || '';
  const input = await showModalPrompt('Endereço MAC (WoL)', `Digite o endereço MAC físico do computador ${list[idx].alias || list[idx].id} (ex: 00:1A:2B:3C:4D:5E):`, current, '⚡');
  if (input === null) return;
  list[idx].mac = input.trim().toUpperCase();
  localStorage.setItem('ra_saved_devices', JSON.stringify(list));
  loadRecentConnections();
}

// Sessão expirada por inatividade (decidido pelo host): encerra o viewer, apaga a senha salva
// deste computador e limpa o campo, para que a senha seja exigida novamente ao reconectar.
async function handleSessionTimeout(text) {
  // Idempotente: o aviso chega pelo DataChannel e pelo signaling; só o primeiro age.
  if (!isConnected && viewerContainer.style.display === 'none') return;
  const expiredId = currentTargetId;
  closeViewer();
  clearSavedPassword(expiredId);
  const pwdInput = document.getElementById('target-pwd');
  if (pwdInput) pwdInput.value = '';
  await showModalAlert('Sessão Expirada', text || 'Sessão expirada por inatividade. Informe a senha novamente para reconectar.', '🔒');
}

function clearSavedPassword(id) {
  if (!id) return;
  try {
    const list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
    list.forEach((item) => { if (item.id === id) item.password = ''; });
    localStorage.setItem('ra_saved_devices', JSON.stringify(list));
    loadRecentConnections();
  } catch (e) {}
}

function removeRecentConnection(idx) {
  let list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
  list.splice(idx, 1);
  localStorage.setItem('ra_saved_devices', JSON.stringify(list));
  loadRecentConnections();
}

function isSavePasswordsEnabled() {
  const pref = localStorage.getItem('ra_pref_save_passwords');
  return pref === null ? true : pref === 'true';
}

function toggleSavePasswordsPreference(enabled) {
  localStorage.setItem('ra_pref_save_passwords', enabled ? 'true' : 'false');
  if (!enabled) {
    // Limpa senhas já salvas dos dispositivos
    let list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
    list.forEach(item => { item.password = ''; });
    localStorage.setItem('ra_saved_devices', JSON.stringify(list));
    loadRecentConnections();
  }
}

function saveRecentConnection(id, password, alias, mac) {
  let list = JSON.parse(localStorage.getItem('ra_saved_devices') || '[]');
  const existing = list.find((x) => x.id === id);
  const finalMac = mac || (existing ? existing.mac : '');
  const finalAlias = alias || (existing ? existing.alias : '');
  const isPinned = existing ? !!existing.pinned : false;
  const shouldSavePwd = isSavePasswordsEnabled();
  const finalPassword = shouldSavePwd ? (password || (existing ? existing.password : '')) : '';

  list = [{ id: id, password: finalPassword, alias: finalAlias, mac: finalMac, pinned: isPinned }, ...list.filter((x) => x.id !== id)].slice(0, 15);
  list.sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0));
  localStorage.setItem('ra_saved_devices', JSON.stringify(list));
  loadRecentConnections();
}

async function openClipboardModal() {
  const text = await showModalPrompt(
    'Colar Texto Remoto',
    'Digite ou cole o texto que deseja injetar diretamente no computador remoto:',
    '',
    '📋',
    'Colar Texto',
    'Cancelar'
  );
  if (text) {
    sendControl({ t: 'clip', text: text });
    await showModalAlert('Texto Injetado', 'Texto enviado e colado com sucesso no computador remoto!', '✅');
  }
}

function triggerFileUpload() {
  const input = document.getElementById('viewer-file-input');
  if (input) input.click();
}

async function handleViewerFileSelect(files) {
  if (!files || files.length === 0) return;
  for (const file of files) {
    await sendFileInChunks(file);
  }
  const input = document.getElementById('viewer-file-input');
  if (input) input.value = '';
}

async function sendFileInChunks(file) {
  const chunkSize = 48 * 1024; // 48KB per chunk
  const totalChunks = Math.ceil(file.size / chunkSize);

  const hud = document.getElementById('desktop-file-progress-hud');
  const nameEl = document.getElementById('desk-file-name');
  const pctEl = document.getElementById('desk-file-pct');
  const barEl = document.getElementById('desk-file-bar');
  const bytesEl = document.getElementById('desk-file-bytes');
  const speedEl = document.getElementById('desk-file-speed');

  if (hud) hud.style.display = 'block';
  if (nameEl) nameEl.innerText = file.name;
  if (pctEl) pctEl.innerText = '0%';
  if (barEl) barEl.style.width = '0%';

  sendControl({ t: 'file_start', file_name: file.name, file_size: file.size });

  let sentBytes = 0;
  const startTime = performance.now();

  for (let i = 0; i < totalChunks; i++) {
    const start = i * chunkSize;
    const end = Math.min(file.size, start + chunkSize);
    const slice = file.slice(start, end);

    const base64Chunk = await new Promise((resolve) => {
      const r = new FileReader();
      r.onload = () => {
        const b64 = r.result.split(',')[1];
        resolve(b64);
      };
      r.readAsDataURL(slice);
    });

    sendControl({
      t: 'file_chunk',
      file_name: file.name,
      chunk: base64Chunk,
      seq: i + 1
    });

    sentBytes += (end - start);
    const pct = Math.round((sentBytes / file.size) * 100);
    const elapsedSec = (performance.now() - startTime) / 1000;
    const speedKB = elapsedSec > 0 ? (sentBytes / 1024 / elapsedSec) : 0;
    const speedText = speedKB > 1024 ? `${(speedKB / 1024).toFixed(1)} MB/s` : `${Math.round(speedKB)} KB/s`;

    if (pctEl) pctEl.innerText = `${pct}%`;
    if (barEl) barEl.style.width = `${pct}%`;
    if (bytesEl) bytesEl.innerText = `${(sentBytes / (1024*1024)).toFixed(1)} / ${(file.size / (1024*1024)).toFixed(1)} MB`;
    if (speedEl) speedEl.innerText = speedText;

    await new Promise(r => setTimeout(r, 6));
  }

  sendControl({ t: 'file_end', file_name: file.name });
  if (bytesEl) bytesEl.innerText = '✅ Concluído! Salvo em Downloads\\RemoteAccess_Transfers';
  if (speedEl) speedEl.innerText = '';
  setTimeout(() => {
    if (hud) hud.style.display = 'none';
  }, 3000);
}

window.addEventListener('DOMContentLoaded', () => {
  const cWrapper = document.getElementById('canvas-wrapper');
  const dropOverlay = document.getElementById('desktop-drop-overlay');
  if (cWrapper) {
    cWrapper.addEventListener('dragenter', (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dropOverlay) dropOverlay.style.display = 'flex';
    });
    cWrapper.addEventListener('dragover', (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dropOverlay) dropOverlay.style.display = 'flex';
    });
    cWrapper.addEventListener('dragleave', (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dropOverlay) dropOverlay.style.display = 'none';
    });
    cWrapper.addEventListener('drop', async (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (dropOverlay) dropOverlay.style.display = 'none';
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
        for (const file of e.dataTransfer.files) {
          await sendFileInChunks(file);
        }
      }
    });
  }

  window.addEventListener('paste', (e) => {
    if (!isConnected || isObserverMode) return;
    if (document.activeElement && (document.activeElement.tagName === 'INPUT' || document.activeElement.tagName === 'TEXTAREA' || document.activeElement.tagName === 'SELECT')) {
      return;
    }
    const text = (e.clipboardData || window.clipboardData).getData('text');
    e.preventDefault();
    if (text) {
      sendControl({ t: 'clip', text: text });
    } else {
      sendSystemAction('ctrl_v');
    }
  });
});

window.addEventListener('beforeunload', () => {
  try {
    if (isConnected && currentTargetId) {
      if (inputChannel && inputChannel.readyState === 'open') {
        inputChannel.send(JSON.stringify({ t: 'sys_cmd', cmd: 'close' }));
      }
      if (signalingWS && signalingWS.readyState === WebSocket.OPEN) {
        signalingWS.send(JSON.stringify({
          action: 'close',
          id: currentClientSessionId,
          targetId: currentTargetId
        }));
      }
    }
  } catch (e) {}
});

// Reativação imediata ao voltar para a aba/janela (evita desconexão espúria por throttling de timer)
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') {
    ensureAppAudioRunning();
    if (isConnected) {
      sendControl({ t: 'ping', ts: performance.now() });
    }
  }
});

// Suporte a rolagem horizontal via mouse wheel na dock toolbar caso tela seja ultra compacta
const dockContentEl = document.querySelector('.dock-content');
if (dockContentEl) {
  dockContentEl.addEventListener('wheel', (e) => {
    if (dockContentEl.scrollWidth > dockContentEl.clientWidth) {
      dockContentEl.scrollLeft += e.deltaY;
      e.preventDefault();
    }
  }, { passive: false });
}

// =========================================================================
// Dual-Pane File Manager Engine (AnyDesk Style)
// =========================================================================
let fmCurrentRemotePath = '';
let fmRemoteSelectedFile = null;
let fmRemoteHistory = [];
let fmIncomingDownloads = {}; // fileName -> { chunks, receivedBytes, size, startTime }
let isFileManagerOnlyMode = false;

// Local File Manager State
let fmLocalDirectoryHandle = null;
let fmLocalDirectoryHistory = [];
let fmLocalCurrentPathName = '';
let fmLocalFilesList = []; // Array of { name, is_dir, size, mod_time, handle, fileObj }
let fmLocalSelectedFile = null;
let fmContextMenuTarget = null;

function openFileManagerModal() {
  const modal = document.getElementById('file-manager-modal');
  if (modal) modal.style.display = 'flex';
  const targetBadge = document.getElementById('fm-target-badge');
  if (targetBadge && currentTargetId) {
    targetBadge.innerText = 'Host: ' + formatID(currentTargetId);
  }
  requestRemoteFSList('');
  if (fmLocalFilesList.length === 0) {
    renderFMLocalTable();
  }
}

function closeFileManagerModal() {
  const modal = document.getElementById('file-manager-modal');
  if (modal) modal.style.display = 'none';
  fmDismissContextMenu();
  if (isFileManagerOnlyMode) {
    closeViewer();
  }
}

async function connectToFileManager() {
  isFileManagerOnlyMode = true;
  await connectToRemote();
}

function requestRemoteFSList(path) {
  sendControl({ t: 'fs_list', path: path || fmCurrentRemotePath });
}

function handleFSListResponse(msg) {
  if (msg.drives && msg.drives.length > 0) {
    const drivesSelect = document.getElementById('fm-remote-drives');
    if (drivesSelect) {
      drivesSelect.innerHTML = msg.drives.map(d => `<option value="${d}" ${msg.path && msg.path.startsWith(d) ? 'selected' : ''}>${d}</option>`).join('');
    }
  }

  if (msg.path) {
    if (fmCurrentRemotePath && fmCurrentRemotePath !== msg.path && !fmRemoteHistory.includes(fmCurrentRemotePath)) {
      fmRemoteHistory.push(fmCurrentRemotePath);
    }
    fmCurrentRemotePath = msg.path;
    const pathInput = document.getElementById('fm-remote-path-input');
    if (pathInput) pathInput.value = msg.path;
  }

  const tbody = document.getElementById('fm-remote-table-body');
  if (!tbody) return;

  if (msg.status && msg.status !== 'ok') {
    tbody.innerHTML = `<tr><td colspan="4" style="color: #f87171; text-align: center; padding: 1.5rem;">⚠️ ${msg.status}</td></tr>`;
    return;
  }

  const items = msg.items || [];
  if (items.length === 0) {
    tbody.innerHTML = `<tr><td colspan="4" style="color: #94a3b8; text-align: center; padding: 1.5rem;">(Pasta vazia)</td></tr>`;
    return;
  }

  tbody.innerHTML = items.map((it) => {
    const icon = it.is_dir ? '📁' : '📄';
    const sizeStr = it.is_dir ? '' : formatFileSize(it.size);
    const dateStr = it.mod_time ? new Date(it.mod_time * 1000).toLocaleString('pt-BR') : '-';
    const isSelected = fmRemoteSelectedFile && fmRemoteSelectedFile.name === it.name;
    const bg = isSelected ? 'rgba(56,189,248,0.18)' : 'transparent';
    return `
      <tr style="border-bottom: 1px solid rgba(255,255,255,0.05); cursor: pointer; background: ${bg}; transition: background 0.15s ease;"
          onmouseenter="if(!${isSelected}) this.style.background='rgba(56,189,248,0.08)'"
          onmouseleave="if(!${isSelected}) this.style.background='transparent'"
          onclick="fmSelectRemoteItem('${escapeQuotes(it.name)}', ${it.is_dir}, ${it.size || 0}, ${it.mod_time || 0})"
          ondblclick="fmItemDblClick('${escapeQuotes(it.name)}', ${it.is_dir})"
          oncontextmenu="fmHandleRemoteItemContextMenu(event, '${escapeQuotes(it.name)}', ${it.is_dir}, ${it.size || 0})">
        <td style="padding: 0.45rem 0.75rem; color: #fff; font-weight: ${it.is_dir ? '700' : '500'};">
          <span style="margin-right: 6px;">${icon}</span>${it.name}
        </td>
        <td style="padding: 0.45rem 0.5rem; color: #94a3b8; font-family: monospace;">${sizeStr}</td>
        <td style="padding: 0.45rem 0.5rem; color: #94a3b8; font-size: 0.72rem;">${dateStr}</td>
        <td style="padding: 0.45rem 0.5rem; text-align: right; white-space: nowrap;">
          ${!it.is_dir ? `<button onclick="event.stopPropagation(); fmDownloadFile('${escapeQuotes(it.name)}')" title="Baixar para Este PC" style="background: rgba(34,197,94,0.2); border: 1px solid rgba(34,197,94,0.4); color: #4ade80; border-radius: 4px; padding: 2px 6px; font-size: 0.7rem; cursor: pointer; margin-right: 4px;">⬇️</button>` : ''}
          <button onclick="event.stopPropagation(); fmDeleteItem('${escapeQuotes(it.name)}')" title="Excluir" style="background: rgba(239,68,68,0.2); border: 1px solid rgba(239,68,68,0.4); color: #f87171; border-radius: 4px; padding: 2px 6px; font-size: 0.7rem; cursor: pointer;">🗑️</button>
        </td>
      </tr>
    `;
  }).join('');
}

function handleFSOpResult(msg) {
  if (msg.status === 'upload_ok') {
    requestRemoteFSList(fmCurrentRemotePath);
    showToast(`✅ Arquivo enviado com sucesso: ${msg.file_name || ''}`);
  }
}

function escapeQuotes(str) {
  return (str || '').replace(/'/g, "\\'").replace(/"/g, '&quot;');
}

function formatFileSize(bytes) {
  if (!bytes || bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

function fmSelectRemoteItem(name, isDir, size, modTime) {
  fmRemoteSelectedFile = { name, isDir, size, modTime };
  // Visual highlight
  const tbody = document.getElementById('fm-remote-table-body');
  if (tbody) {
    const rows = tbody.querySelectorAll('tr');
    rows.forEach(r => {
      const isMatch = r.innerText.includes(name);
      r.style.background = isMatch ? 'rgba(56,189,248,0.18)' : 'transparent';
    });
  }
}

function fmItemDblClick(name, isDir) {
  if (isDir) {
    const newPath = fmCurrentRemotePath.endsWith('\\') || fmCurrentRemotePath.endsWith('/') 
      ? fmCurrentRemotePath + name 
      : fmCurrentRemotePath + '\\' + name;
    requestRemoteFSList(newPath);
  } else {
    fmDownloadFile(name);
  }
}

function fmNavigateUp() {
  if (!fmCurrentRemotePath) return;
  const parts = fmCurrentRemotePath.replace(/[\\/]+$/, '').split(/[\\/]/);
  if (parts.length <= 1) return;
  parts.pop();
  let upPath = parts.join('\\');
  if (upPath.endsWith(':')) upPath += '\\';
  requestRemoteFSList(upPath);
}

function fmRefreshRemote() {
  requestRemoteFSList(fmCurrentRemotePath);
}

function fmChangeRemoteDrive(drive) {
  requestRemoteFSList(drive);
}

async function fmPromptNewFolder() {
  const folderName = await showModalPrompt('Nova Pasta Remota', 'Nome da nova pasta a ser criada em ' + fmCurrentRemotePath + ':', '', '➕');
  if (folderName && folderName.trim()) {
    sendControl({ t: 'fs_mkdir', path: fmCurrentRemotePath, file_name: folderName.trim() });
  }
}

async function fmDeleteItem(name) {
  const targetPath = fmCurrentRemotePath.endsWith('\\') ? fmCurrentRemotePath + name : fmCurrentRemotePath + '\\' + name;
  const ok = await showModalConfirm('Excluir Arquivo/Pasta', 'Deseja realmente excluir permanentemente:\n' + targetPath + ' ?', '🗑️', 'Excluir', 'Cancelar');
  if (ok) {
    sendControl({ t: 'fs_delete', path: targetPath });
  }
}

function fmDownloadFile(name) {
  const targetPath = fmCurrentRemotePath.endsWith('\\') ? fmCurrentRemotePath + name : fmCurrentRemotePath + '\\' + name;
  sendControl({ t: 'fs_download', path: targetPath });
  addFMQueueItem(name, 'download', 'Iniciando download...');
}

// =========================================================================
// Local File Explorer Engine (Left Pane)
// =========================================================================
async function fmOpenLocalDirectory() {
  if ('showDirectoryPicker' in window) {
    try {
      const dirHandle = await window.showDirectoryPicker();
      fmLocalDirectoryHandle = dirHandle;
      fmLocalDirectoryHistory = [];
      fmLocalCurrentPathName = dirHandle.name;
      const pathInput = document.getElementById('fm-local-path-input');
      if (pathInput) pathInput.value = '📂 ' + dirHandle.name;
      await fmReadLocalDirectory(dirHandle);
    } catch (err) {
      if (err.name !== 'AbortError') {
        document.getElementById('fm-local-file-picker').click();
      }
    }
  } else {
    document.getElementById('fm-local-file-picker').click();
  }
}

async function fmReadLocalDirectory(dirHandle) {
  const items = [];
  try {
    for await (const entry of dirHandle.values()) {
      if (entry.kind === 'file') {
        const file = await entry.getFile();
        items.push({
          name: entry.name,
          is_dir: false,
          size: file.size,
          mod_time: Math.floor(file.lastModified / 1000),
          handle: entry,
          fileObj: file
        });
      } else if (entry.kind === 'directory') {
        items.push({
          name: entry.name,
          is_dir: true,
          size: 0,
          mod_time: 0,
          handle: entry
        });
      }
    }
  } catch (err) {
    console.error('[FM Local] Erro ao ler pasta:', err);
  }

  items.sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1;
    return a.name.localeCompare(b.name, undefined, { sensitivity: 'base' });
  });

  fmLocalFilesList = items;
  renderFMLocalTable();
}

async function fmNavigateLocalHome() {
  if (fmLocalDirectoryHistory.length > 0) {
    fmLocalDirectoryHandle = fmLocalDirectoryHistory[0];
    fmLocalDirectoryHistory = [];
    fmLocalCurrentPathName = fmLocalDirectoryHandle.name;
    const pathInput = document.getElementById('fm-local-path-input');
    if (pathInput) pathInput.value = '📂 ' + fmLocalDirectoryHandle.name;
    await fmReadLocalDirectory(fmLocalDirectoryHandle);
  } else {
    fmLocalFilesList = [];
    fmLocalCurrentPathName = '';
    const pathInput = document.getElementById('fm-local-path-input');
    if (pathInput) pathInput.value = '';
    renderFMLocalTable();
  }
}

async function fmNavigateLocalUp() {
  if (fmLocalDirectoryHistory.length > 0) {
    const parentHandle = fmLocalDirectoryHistory.pop();
    fmLocalDirectoryHandle = parentHandle;
    fmLocalCurrentPathName = parentHandle.name;
    const pathInput = document.getElementById('fm-local-path-input');
    if (pathInput) pathInput.value = '📂 ' + parentHandle.name;
    await fmReadLocalDirectory(parentHandle);
  }
}

async function fmLocalItemDblClick(name, isDir) {
  const item = fmLocalFilesList.find(x => x.name === name);
  if (!item) return;

  if (isDir && item.handle) {
    fmLocalDirectoryHistory.push(fmLocalDirectoryHandle);
    fmLocalDirectoryHandle = item.handle;
    fmLocalCurrentPathName = item.name;
    const pathInput = document.getElementById('fm-local-path-input');
    if (pathInput) pathInput.value = '📂 ' + item.name;
    await fmReadLocalDirectory(item.handle);
  } else if (!isDir && item.fileObj) {
    // Double click on local file sends it directly to remote
    await sendFileInChunksToDir(item.fileObj, fmCurrentRemotePath);
    fmRefreshRemote();
  }
}

function fmSelectLocalItem(name, isDir) {
  const item = fmLocalFilesList.find(x => x.name === name);
  if (item) {
    fmLocalSelectedFile = item;
    const tbody = document.getElementById('fm-local-table-body');
    if (tbody) {
      const rows = tbody.querySelectorAll('tr');
      rows.forEach(r => {
        const isMatch = r.innerText.includes(name);
        r.style.background = isMatch ? 'rgba(56,189,248,0.18)' : 'transparent';
      });
    }
  }
}

function renderFMLocalTable() {
  const tbody = document.getElementById('fm-local-table-body');
  if (!tbody) return;

  if (fmLocalFilesList.length === 0) {
    tbody.innerHTML = `
      <tr><td colspan="4" style="text-align: center; padding: 2rem; color: #94a3b8;">
        <div style="font-size: 1.8rem; margin-bottom: 0.4rem;">📥</div>
        Clique em <strong>📂 Pasta</strong>, <strong>📄 Arquivos</strong> ou arraste arquivos aqui.
      </td></tr>
    `;
    return;
  }

  tbody.innerHTML = fmLocalFilesList.map((it) => {
    const icon = it.is_dir ? '📁' : '📄';
    const sizeStr = it.is_dir ? '' : formatFileSize(it.size);
    const dateStr = it.mod_time ? new Date(it.mod_time * 1000).toLocaleString('pt-BR') : '-';
    const isSelected = fmLocalSelectedFile && fmLocalSelectedFile.name === it.name;
    const bg = isSelected ? 'rgba(56,189,248,0.18)' : 'transparent';
    return `
      <tr style="border-bottom: 1px solid rgba(255,255,255,0.05); cursor: pointer; background: ${bg}; transition: background 0.15s ease;"
          onmouseenter="if(!${isSelected}) this.style.background='rgba(56,189,248,0.08)'"
          onmouseleave="if(!${isSelected}) this.style.background='transparent'"
          onclick="fmSelectLocalItem('${escapeQuotes(it.name)}', ${it.is_dir})"
          ondblclick="fmLocalItemDblClick('${escapeQuotes(it.name)}', ${it.is_dir})">
        <td style="padding: 0.45rem 0.75rem; color: #fff; font-weight: ${it.is_dir ? '700' : '500'};">
          <span style="margin-right: 6px;">${icon}</span>${it.name}
        </td>
        <td style="padding: 0.45rem 0.5rem; color: #94a3b8; font-family: monospace;">${sizeStr}</td>
        <td style="padding: 0.45rem 0.5rem; color: #94a3b8; font-size: 0.72rem;">${dateStr}</td>
        <td style="padding: 0.45rem 0.5rem; text-align: right; white-space: nowrap;">
          ${!it.is_dir ? `<button onclick="event.stopPropagation(); fmUploadSingleLocalItem('${escapeQuotes(it.name)}')" title="Enviar para a pasta remota aberta" style="background: rgba(56,189,248,0.2); border: 1px solid rgba(56,189,248,0.4); color: #38bdf8; border-radius: 4px; padding: 2px 6px; font-size: 0.7rem; cursor: pointer;">➔</button>` : ''}
        </td>
      </tr>
    `;
  }).join('');
}

async function fmUploadSingleLocalItem(name) {
  const item = fmLocalFilesList.find(x => x.name === name);
  if (item && item.fileObj) {
    await sendFileInChunksToDir(item.fileObj, fmCurrentRemotePath);
    fmRefreshRemote();
  }
}

function fmHandleLocalDragOver(e) {
  e.preventDefault();
  const container = document.getElementById('fm-local-container');
  if (container) container.style.outline = '2px dashed #38bdf8';
}

function fmHandleLocalDragLeave(e) {
  const container = document.getElementById('fm-local-container');
  if (container) container.style.outline = 'none';
}

async function fmHandleLocalDrop(e) {
  e.preventDefault();
  const container = document.getElementById('fm-local-container');
  if (container) container.style.outline = 'none';

  if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length > 0) {
    handleFileManagerUpload(e.dataTransfer.files);
  }
}

// =========================================================================
// Context Menu & Middle Action Handlers
// =========================================================================
function fmHandleRemoteItemContextMenu(e, name, isDir, size) {
  e.preventDefault();
  e.stopPropagation();
  fmContextMenuTarget = { name, isDir, size };
  fmSelectRemoteItem(name, isDir, size, 0);

  const menu = document.getElementById('fm-context-menu');
  if (!menu) return;

  const downloadBtn = document.getElementById('fm-ctx-download');
  const openBtn = document.getElementById('fm-ctx-open');
  if (downloadBtn) downloadBtn.style.display = isDir ? 'none' : 'flex';
  if (openBtn) openBtn.style.display = isDir ? 'flex' : 'none';

  menu.style.left = Math.min(window.innerWidth - 200, e.clientX) + 'px';
  menu.style.top = Math.min(window.innerHeight - 200, e.clientY) + 'px';
  menu.style.display = 'block';
}

function fmHandleRemoteTableContextMenu(e) {
  if (e.target && e.target.closest('tr')) return;
  e.preventDefault();
  fmContextMenuTarget = null;
  const menu = document.getElementById('fm-context-menu');
  if (!menu) return;

  const downloadBtn = document.getElementById('fm-ctx-download');
  const openBtn = document.getElementById('fm-ctx-open');
  const deleteBtn = document.getElementById('fm-ctx-delete');
  if (downloadBtn) downloadBtn.style.display = 'none';
  if (openBtn) openBtn.style.display = 'none';
  if (deleteBtn) deleteBtn.style.display = 'none';

  menu.style.left = Math.min(window.innerWidth - 200, e.clientX) + 'px';
  menu.style.top = Math.min(window.innerHeight - 200, e.clientY) + 'px';
  menu.style.display = 'block';
}

function fmDismissContextMenu() {
  const menu = document.getElementById('fm-context-menu');
  if (menu) menu.style.display = 'none';
  fmContextMenuTarget = null;
}

function fmContextAction(action) {
  const target = fmContextMenuTarget;
  fmDismissContextMenu();

  switch (action) {
    case 'download':
      if (target && !target.isDir) {
        fmDownloadFile(target.name);
      }
      break;
    case 'open':
      if (target && target.isDir) {
        fmItemDblClick(target.name, true);
      }
      break;
    case 'delete':
      if (target) {
        fmDeleteItem(target.name);
      }
      break;
    case 'mkdir':
      fmPromptNewFolder();
      break;
    case 'refresh':
      fmRefreshRemote();
      break;
  }
}

async function triggerFMPushUpload() {
  // If a local file is selected, upload it
  if (fmLocalSelectedFile && fmLocalSelectedFile.fileObj) {
    await sendFileInChunksToDir(fmLocalSelectedFile.fileObj, fmCurrentRemotePath);
    fmRefreshRemote();
    return;
  }
  // Otherwise, if files are staged in local list, upload all
  const fileItems = fmLocalFilesList.filter(x => !x.is_dir && x.fileObj);
  if (fileItems.length > 0) {
    for (const item of fileItems) {
      await sendFileInChunksToDir(item.fileObj, fmCurrentRemotePath);
    }
    fmRefreshRemote();
    return;
  }
  // Fallback to file picker
  document.getElementById('fm-local-file-picker').click();
}

function triggerFMPullDownload() {
  if (fmRemoteSelectedFile && !fmRemoteSelectedFile.isDir) {
    fmDownloadFile(fmRemoteSelectedFile.name);
  } else {
    showToast('Selecione um arquivo na lista remota para baixar.');
  }
}

// =========================================================================
// File Transfer Chunks & Queue Management
// =========================================================================
function handleIncomingFileStart(msg) {
  fmIncomingDownloads[msg.file_name] = {
    chunks: [],
    receivedBytes: 0,
    size: msg.file_size || 0,
    startTime: performance.now()
  };
  addFMQueueItem(msg.file_name, 'download', 'Baixando...', msg.file_size || 0);
}

function handleIncomingFileChunk(msg) {
  const dl = fmIncomingDownloads[msg.file_name];
  if (dl && msg.chunk) {
    dl.chunks.push(msg.chunk);
    dl.receivedBytes += Math.round((msg.chunk.length * 3) / 4);
    const pct = dl.size > 0 ? Math.min(100, Math.round((dl.receivedBytes / dl.size) * 100)) : 50;
    const speedStr = formatFileSize(dl.receivedBytes) + (dl.size > 0 ? ' / ' + formatFileSize(dl.size) : '');
    updateFMQueueProgress(msg.file_name, pct, `Baixando... (${speedStr})`);
  }
}

function handleIncomingFileEnd(msg) {
  const dl = fmIncomingDownloads[msg.file_name];
  if (dl) {
    const byteArrays = [];
    for (const b64 of dl.chunks) {
      const byteCharacters = atob(b64);
      const byteNumbers = new Array(byteCharacters.length);
      for (let i = 0; i < byteCharacters.length; i++) {
        byteNumbers[i] = byteCharacters.charCodeAt(i);
      }
      byteArrays.push(new Uint8Array(byteNumbers));
    }
    const blob = new Blob(byteArrays);
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = msg.file_name;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
    delete fmIncomingDownloads[msg.file_name];
    updateFMQueueProgress(msg.file_name, 100, '✅ Concluído (Download)');
  }
}

async function handleFileManagerUpload(files) {
  if (!files || files.length === 0) return;
  const items = Array.from(files).map(f => ({
    name: f.name,
    is_dir: false,
    size: f.size,
    mod_time: Math.floor(f.lastModified / 1000),
    fileObj: f
  }));
  fmLocalFilesList = items;
  const pathInput = document.getElementById('fm-local-path-input');
  if (pathInput) pathInput.value = `${files.length} arquivo(s) selecionado(s)`;
  renderFMLocalTable();

  for (const file of files) {
    await sendFileInChunksToDir(file, fmCurrentRemotePath);
  }
  fmRefreshRemote();
}

async function sendFileInChunksToDir(file, destDir) {
  addFMQueueItem(file.name, 'upload', 'Enviando...', file.size);
  const chunkSize = 48 * 1024;
  const totalChunks = Math.ceil(file.size / chunkSize);

  sendControl({ t: 'file_start', file_name: file.name, file_size: file.size, dest_dir: destDir });

  let sentBytes = 0;
  for (let i = 0; i < totalChunks; i++) {
    const start = i * chunkSize;
    const end = Math.min(file.size, start + chunkSize);
    const slice = file.slice(start, end);

    const base64Chunk = await new Promise((resolve) => {
      const r = new FileReader();
      r.onload = () => resolve(r.result.split(',')[1]);
      r.readAsDataURL(slice);
    });

    sendControl({
      t: 'file_chunk',
      file_name: file.name,
      chunk: base64Chunk,
      seq: i + 1
    });

    sentBytes += (end - start);
    const pct = Math.round((sentBytes / file.size) * 100);
    const speedStr = formatFileSize(sentBytes) + ' / ' + formatFileSize(file.size);
    updateFMQueueProgress(file.name, pct, `Enviando... (${speedStr})`);
    await new Promise(r => setTimeout(r, 6));
  }

  sendControl({ t: 'file_end', file_name: file.name, dest_dir: destDir });
  updateFMQueueProgress(file.name, 100, '✅ Concluído (Upload)');
}

function addFMQueueItem(fileName, type, status, totalBytes) {
  const queue = document.getElementById('fm-queue-list');
  if (!queue) return;
  const emptyEl = document.getElementById('fm-queue-empty');
  if (emptyEl) emptyEl.style.display = 'none';

  const countEl = document.getElementById('fm-queue-count');
  if (countEl) countEl.innerText = parseInt(countEl.innerText || 0) + 1;

  const safeId = 'fm-queue-' + btoa(unescape(encodeURIComponent(fileName))).replace(/[^a-zA-Z0-9]/g, '');
  const existing = document.getElementById(safeId);
  if (existing) existing.remove();

  const item = document.createElement('div');
  item.id = safeId;
  item.className = 'fm-queue-item-card';
  item.style.cssText = 'background: rgba(255,255,255,0.03); border: 1px solid rgba(255,255,255,0.08); border-radius: 6px; padding: 0.5rem; font-size: 0.75rem;';
  const sizeBadge = totalBytes ? ` <span style="color:#94a3b8; font-weight:normal;">(${formatFileSize(totalBytes)})</span>` : '';
  item.innerHTML = `
    <div style="display: flex; justify-content: space-between; font-weight: 600; color: #fff; margin-bottom: 4px;">
      <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 170px;" title="${fileName}">${type === 'upload' ? '⬆️' : '⬇️'} ${fileName}${sizeBadge}</span>
      <span id="${safeId}-pct" style="color: #38bdf8;">0%</span>
    </div>
    <div style="width: 100%; height: 4px; background: rgba(255,255,255,0.1); border-radius: 2px; overflow: hidden;">
      <div id="${safeId}-bar" style="width: 0%; height: 100%; background: linear-gradient(90deg, #38bdf8, #4ade80); transition: width 0.1s ease;"></div>
    </div>
    <div id="${safeId}-status" style="font-size: 0.7rem; color: #94a3b8; margin-top: 4px;">${status}</div>
  `;
  queue.prepend(item);
}

function updateFMQueueProgress(fileName, pct, statusText) {
  const safeId = 'fm-queue-' + btoa(unescape(encodeURIComponent(fileName))).replace(/[^a-zA-Z0-9]/g, '');
  const pctEl = document.getElementById(safeId + '-pct');
  const barEl = document.getElementById(safeId + '-bar');
  const statusEl = document.getElementById(safeId + '-status');

  if (pctEl) pctEl.innerText = pct + '%';
  if (barEl) barEl.style.width = pct + '%';
  if (statusText && statusEl) statusEl.innerText = statusText;
}

function fmClearFinishedQueue() {
  const queue = document.getElementById('fm-queue-list');
  if (!queue) return;
  const items = queue.querySelectorAll('.fm-queue-item-card');
  let remaining = 0;
  items.forEach(el => {
    if (el.innerText.includes('Concluído')) {
      el.remove();
    } else {
      remaining++;
    }
  });
  const countEl = document.getElementById('fm-queue-count');
  if (countEl) countEl.innerText = remaining;
  if (remaining === 0) {
    const emptyEl = document.getElementById('fm-queue-empty');
    if (emptyEl) emptyEl.style.display = 'block';
  }
}

// =====================================================
// Floating Tooltips (70ms hover, viewport clamped)
// =====================================================
function initFloatingTooltips() {
  const tip = document.getElementById('ra-tooltip');
  if (!tip) return;
  let showTimer = null;
  let activeEl = null;

  function positionTip(el) {
    const rect = el.getBoundingClientRect();
    tip.style.left = '0px';
    tip.style.top = '0px';
    const tipRect = tip.getBoundingClientRect();
    let left = rect.left + (rect.width / 2) - (tipRect.width / 2);
    let top = rect.top - tipRect.height - 8;
    if (top < 8) top = rect.bottom + 8;
    if (left < 8) left = 8;
    if (left + tipRect.width > window.innerWidth - 8) {
      left = window.innerWidth - tipRect.width - 8;
    }
    tip.style.left = Math.round(left) + 'px';
    tip.style.top = Math.round(top) + 'px';
  }

  document.addEventListener('mouseover', (e) => {
    const target = e.target.closest('[title], [data-tooltip]');
    if (!target) return;
    const rawTitle = target.getAttribute('title');
    if (rawTitle) {
      target.setAttribute('data-tooltip', rawTitle);
      target.removeAttribute('title');
    }
    const text = target.getAttribute('data-tooltip');
    if (!text) return;
    activeEl = target;
    clearTimeout(showTimer);
    showTimer = setTimeout(() => {
      if (activeEl !== target) return;
      tip.textContent = text;
      tip.classList.add('visible');
      positionTip(target);
    }, 70);
  });

  document.addEventListener('mouseout', (e) => {
    const target = e.target.closest('[data-tooltip]');
    if (!target || target !== activeEl) return;
    if (e.relatedTarget && target.contains(e.relatedTarget)) return;
    clearTimeout(showTimer);
    activeEl = null;
    tip.classList.remove('visible');
  });

  document.addEventListener('mousedown', () => {
    clearTimeout(showTimer);
    tip.classList.remove('visible');
  });
}

// =====================================================
// Fleet Cloud Tab (Frota na Nuvem)
// =====================================================
let fleetHostsCache = [];
let fleetPollTimer = null;

function getCloudHttpBase() {
  let raw = (myHostInfo.signalingURL || '').trim();
  if (!raw) return '';
  if (raw.startsWith('wss://')) raw = 'https://' + raw.slice(6);
  else if (raw.startsWith('ws://')) raw = 'http://' + raw.slice(5);
  else if (!raw.startsWith('http://') && !raw.startsWith('https://')) raw = 'https://' + raw;
  return raw.replace(/\/ws\/?$/, '').replace(/\/$/, '');
}

function openCloudPanelExternal() {
  const base = getCloudHttpBase();
  if (!base) {
    showModalAlert('Servidor não configurado', 'Configure a URL do servidor de sinalização primeiro.', '⚠️');
    return;
  }
  window.open(base, '_blank', 'noopener');
}

function escapeHtmlFleet(str) {
  return String(str || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

async function authFleetAdmin() {
  const input = document.getElementById('fleet-admin-key-input');
  const key = input ? input.value.trim() : '';
  if (!key) return;
  localStorage.setItem('ra_admin_key', key);
  await loadFleetTab(true);
}

async function loadFleetTab(manual = false) {
  const grid = document.getElementById('fleet-cards-grid');
  const authBox = document.getElementById('fleet-auth-box');

  if (manual && grid) {
    grid.innerHTML = '<span class="empty-state-text">⏳ Carregando máquinas online...</span>';
  }

  const adminKey = localStorage.getItem('ra_admin_key') || '';
  const headers = {};
  if (adminKey) headers['X-Admin-Key'] = adminKey;

  try {
    const res = await fetch('/api/cloud-fleet', { headers });
    if (res.status === 401 || res.status === 403) {
      if (authBox) authBox.style.display = 'flex';
      if (grid) grid.innerHTML = '<span class="empty-state-text">Informe a Admin Key acima para visualizar a frota.</span>';
      return;
    }
    if (!res.ok) throw new Error('HTTP ' + res.status);
    const data = await res.json();
    if (authBox) authBox.style.display = 'none';
    window._fleetLatestVersion = data.latest_version || '1.0.0';
    const rawList = Array.isArray(data.peers) ? data.peers : (Array.isArray(data.hosts) ? data.hosts : []);
    fleetHostsCache = rawList;
    updateFleetKPIs(data, rawList);
    renderFleetCards();
  } catch (err) {
    if (grid) {
      grid.innerHTML = '<span class="empty-state-text">Erro ao consultar cluster (' + escapeHtmlFleet(err.message) + ').</span>';
    }
  }

  if (!fleetPollTimer) {
    fleetPollTimer = setInterval(() => {
      if (currentTab === 'fleet') loadFleetTab(false);
    }, 5000);
  }
}

let activeFleetFilter = 'all';

function setFleetFilter(mode) {
  activeFleetFilter = mode;
  ['all', 'outdated', 'admin'].forEach(m => {
    const btn = document.getElementById('fleet-filter-' + m);
    if (btn) btn.classList.toggle('active', m === mode);
  });
  renderFleetCards();
}

function updateFleetKPIs(data, peers) {
  const latestVer = data.latest_version || '1.0.0';
  const hosts = peers.filter(p => p.is_host !== false);
  const outdated = hosts.filter(p => p.version !== latestVer).length;
  const elH = document.getElementById('fleet-kpi-hosts');
  const elS = document.getElementById('fleet-kpi-sessions');
  const elO = document.getElementById('fleet-kpi-outdated');
  const elU = document.getElementById('fleet-kpi-uptime');
  if (elH) elH.textContent = String(data.host_count ?? hosts.length);
  if (elS) elS.textContent = String(data.active_sessions ?? 0);
  if (elO) elO.textContent = String(outdated);
  if (elU) elU.textContent = formatFleetUptime(data.uptime_sec || 0);
}

function formatFleetUptime(sec) {
  const s = Math.max(0, Number(sec) || 0);
  const h = String(Math.floor(s / 3600)).padStart(2, '0');
  const m = String(Math.floor((s % 3600) / 60)).padStart(2, '0');
  const r = String(s % 60).padStart(2, '0');
  return `${h}:${m}:${r}`;
}

function renderFleetCards() {
  const grid = document.getElementById('fleet-cards-grid');
  const countBadge = document.getElementById('fleet-count-badge');
  const query = (document.getElementById('fleet-search-input')?.value || '').trim().toLowerCase();
  if (!grid) return;

  const latestVer = window._fleetLatestVersion || '1.0.0';
  const myIdClean = (myHostInfo.id || '').replace(/\D/g, '');
  const filtered = fleetHostsCache.filter(h => {
    if (activeFleetFilter === 'outdated' && (!h.is_host || h.version === latestVer)) return false;
    if (activeFleetFilter === 'admin' && !h.is_admin) return false;
    if (!query) return true;
    const ip = h.remote_addr || h.ip || '';
    const hay = `${h.alias || ''} ${h.id || ''} ${ip} ${h.version || ''} ${h.os || ''}`.toLowerCase();
    return hay.includes(query) || String(h.id || '').includes(query.replace(/\s+/g, ''));
  });

  if (countBadge) {
    countBadge.textContent = `${filtered.length} máquina${filtered.length === 1 ? '' : 's'} online`;
  }

  if (filtered.length === 0) {
    grid.innerHTML = '<span class="empty-state-text">Nenhuma máquina encontrada no cluster.</span>';
    return;
  }

  grid.innerHTML = filtered.map(h => {
    const cleanId = String(h.id || '').replace(/\D/g, '');
    const fmtId = cleanId.length === 6 ? `${cleanId.slice(0, 3)} ${cleanId.slice(3)}` : (h.id || cleanId);
    const isHost = h.is_host !== false;
    const isSelf = myIdClean && cleanId === myIdClean;
    const monCount = h.monitors || 1;

    const typeBadge = isHost
      ? '<span class="fleet-badge" style="background:rgba(59,130,246,0.18);color:#93c5fd;border-color:rgba(59,130,246,0.35);">🖥️ HOST</span>'
      : '<span class="fleet-badge">🚀 CLIENTE</span>';
    const osBadge = h.os === 'linux'
      ? '<span class="fleet-badge" style="background:rgba(249,115,22,0.16);color:#fdba74;border-color:rgba(249,115,22,0.35);">🐧 Linux</span>'
      : (h.os === 'windows' ? '<span class="fleet-badge" style="background:rgba(14,165,233,0.16);color:#7dd3fc;border-color:rgba(14,165,233,0.35);">🪟 Win</span>' : (h.os ? `<span class="fleet-badge">${escapeHtmlFleet(h.os)}</span>` : ''));
    let verBadge = '';
    if (isHost) {
      if (h.version && h.version === latestVer) {
        verBadge = `<span class="fleet-badge ver">v${escapeHtmlFleet(h.version)}</span>`;
      } else if (h.version) {
        verBadge = `<span class="fleet-badge" style="background:rgba(245,158,11,0.18);color:#fcd34d;border-color:rgba(245,158,11,0.35);">v${escapeHtmlFleet(h.version)}</span>`;
      } else {
        verBadge = '<span class="fleet-badge">legado</span>';
      }
    }
    const adminBadge = h.is_admin ? '<span class="fleet-badge admin">🛡️ ADMIN</span>' : '';
    const pwSec = Number(h.passwordless_sec) || 0;
    const isPwdless = !!h.passwordless || pwSec > 0;
    const pwdless = isPwdless ? `<span class="fleet-badge" style="background:rgba(245,158,11,0.22);color:#fcd34d;border-color:rgba(245,158,11,0.45);">🔓 Livre${pwSec > 0 ? ' (' + pwSec + 's)' : ''}</span>` : '';
    const inputLockBadge = h.input_blocked ? '<span class="fleet-badge" style="background:rgba(239,68,68,0.2);color:#fca5a5;border-color:rgba(239,68,68,0.45);">🚫 Entrada Travada</span>' : '';
    const monBadge = monCount > 1 ? `<span class="fleet-badge">🖥️ ${monCount} Telas</span>` : '';

    let statusPill = '<span class="fleet-badge ver">● Online</span>';
    if (h.blocked) {
      statusPill = '<span class="fleet-badge" style="background:rgba(239,68,68,0.18);color:#f87171;">🚫 Bloqueado</span>';
    } else if (h.status && h.status.includes('Em Sessão')) {
      statusPill = `<span class="fleet-badge" style="background:rgba(239,68,68,0.18);color:#f87171;">🔴 ${escapeHtmlFleet(h.status)}</span>`;
    } else if (h.active_target_id) {
      statusPill = '<span class="fleet-badge" style="background:rgba(239,68,68,0.18);color:#f87171;">🔴 Em Sessão</span>';
    }

    const ipText = h.remote_addr || h.ip || '-';
    const macPart = h.mac ? ` • ⚡ ${escapeHtmlFleet(h.mac)}` : '';
    const uptimeText = h.uptime || formatFleetUptime(h.duration_sec);
    const hasPwd = typeof h.has_password === 'boolean' ? h.has_password : !isPwdless;
    const safeLabel = escapeHtmlFleet(h.alias || h.id || cleanId);

    let secondaryBtns = '';
    if (isHost) {
      secondaryBtns += `<button class="fleet-btn-icon" style="color:#7dd3fc;" onclick="fleetOpenFiles('${escapeHtmlFleet(cleanId)}', ${hasPwd})" title="Enviar/Gerenciar Arquivos e Fila de Transferência">📁</button>`;
      if (h.mac) {
        secondaryBtns += `<button class="fleet-btn-icon" style="color:#fcd34d;" onclick="fleetTriggerWoL('${escapeHtmlFleet(h.mac)}', '${safeLabel}')" title="Wake-on-LAN (WoL)">⚡</button>`;
      }
      if (h.version) {
        secondaryBtns += `<button class="fleet-btn-icon" style="color:#6ee7b7;" onclick="fleetTriggerUpdate('${escapeHtmlFleet(cleanId)}', '${safeLabel}')" title="Atualizar apenas este PC (auto-update)">⬆️</button>`;
      }
      secondaryBtns += `<button class="fleet-btn-icon" style="color:#93c5fd;" onclick="fleetTriggerPower('${escapeHtmlFleet(cleanId)}', '${safeLabel}', ${hasPwd}, 'reboot')" title="Reiniciar PC (exige senha)">🔄</button>`;
      secondaryBtns += `<button class="fleet-btn-icon" style="color:#fca5a5;" onclick="fleetTriggerPower('${escapeHtmlFleet(cleanId)}', '${safeLabel}', ${hasPwd}, 'shutdown')" title="Desligar PC (exige senha)">⏻</button>`;
      if (h.blocked) {
        secondaryBtns += `<button class="fleet-btn-icon" style="color:#6ee7b7;" onclick="fleetToggleBlock('${escapeHtmlFleet(cleanId)}', false)" title="Desbloquear acesso ao host">🔓</button>`;
      } else {
        secondaryBtns += `<button class="fleet-btn-icon" style="color:#fcd34d;" onclick="fleetToggleBlock('${escapeHtmlFleet(cleanId)}', true)" title="Bloquear acesso ao host">🔒</button>`;
      }
      if (h.os !== 'linux') {
        const nextBlock = !h.input_blocked;
        const lockColor = h.input_blocked ? '#fca5a5' : '#cbd5e1';
        const lockTip = h.input_blocked ? 'Destravar teclado e mouse do PC' : 'Travar teclado e mouse do PC (sem abrir tela)';
        secondaryBtns += `<button class="fleet-btn-icon" style="color:${lockColor};" onclick="fleetToggleBlockInput('${escapeHtmlFleet(cleanId)}', '${safeLabel}', ${hasPwd}, ${nextBlock})" title="${lockTip}">${h.input_blocked ? '🔓⌨️' : '🚫'}</button>`;
      }
    }
    secondaryBtns += `<button class="fleet-btn-icon" style="color:#fca5a5;" onclick="fleetKickPeer('${escapeHtmlFleet(h.id || cleanId)}')" title="Encerrar (Kill)">✕</button>`;

    return `
      <div class="fleet-card bento-enter">
        <div class="fleet-card-head">
          <div style="min-width: 0;">
            <div class="fleet-card-title">${escapeHtmlFleet(h.alias || 'Computador Remoto')}</div>
            <button type="button" class="fleet-card-id" style="border:1px solid var(--border);cursor:pointer;margin-top:4px;" onclick="fleetCopyID('${escapeHtmlFleet(cleanId)}')" title="Copiar ID">${escapeHtmlFleet(fmtId)} 📋</button>
          </div>
          ${statusPill}
        </div>
        <div class="fleet-badges">
          ${typeBadge}${osBadge}${verBadge}${adminBadge}${pwdless}${inputLockBadge}${monBadge}
        </div>
        <div class="fleet-meta">
          <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;" title="${escapeHtmlFleet(ipText)}">${escapeHtmlFleet(ipText)}${macPart}</span>
          <span>⏱️ ${escapeHtmlFleet(uptimeText)}</span>
        </div>
        <div class="fleet-card-actions" style="align-items:center;justify-content:space-between;flex-wrap:wrap;">
          ${isHost
            ? `<button class="fleet-btn-connect" ${isSelf ? 'disabled style="opacity:0.5;cursor:not-allowed;"' : ''} onclick="connectFromFleet('${escapeHtmlFleet(cleanId)}', ${!hasPwd})">${isSelf ? '💻 Este PC' : '🚀 Acessar'}</button>`
            : '<span style="flex:1;font-size:0.75rem;color:var(--text-muted);">Controlador web</span>'}
          <div class="fleet-actions-strip">${secondaryBtns}</div>
        </div>
      </div>
    `;
  }).join('');
}

async function fleetCloudPost(path, body) {
  const adminKey = localStorage.getItem('ra_admin_key') || '';
  const headers = { 'Content-Type': 'application/json' };
  if (adminKey) headers['X-Admin-Key'] = adminKey;
  const res = await fetch('/api/cloud-action?path=' + encodeURIComponent(path), {
    method: 'POST',
    headers,
    body: JSON.stringify(body || {})
  });
  let payload = {};
  try { payload = await res.json(); } catch (e) {}
  if (!res.ok) {
    throw new Error(payload.message || ('HTTP ' + res.status));
  }
  return payload;
}

function fleetCopyID(id) {
  navigator.clipboard?.writeText(id);
}

async function resolveFleetPassword(targetId, hasPwd, promptTitle) {
  if (!hasPwd) return '';
  try {
    const saved = JSON.parse(localStorage.getItem('remoteaccess_recent') || '[]');
    const match = saved.find(item => String(item.id || '').replace(/\D/g, '') === targetId);
    if (match && match.pwd) return match.pwd;
  } catch (e) {}
  return await showModalPrompt(promptTitle || 'Senha de Acesso', `Digite a senha do computador ${targetId}:`, '', '🔑', 'Confirmar', 'Cancelar', 'password');
}

async function fleetOpenFiles(targetId, hasPwd) {
  const pwd = await resolveFleetPassword(targetId, hasPwd, 'Gerenciador de Arquivos');
  if (pwd === null) return;
  isFileManagerOnlyMode = true;
  const idInput = document.getElementById('target-id');
  const pwdInput = document.getElementById('target-pwd');
  if (idInput) idInput.value = targetId;
  if (pwdInput) pwdInput.value = pwd;
  switchTab('client');
  connectToRemote();
}

async function fleetTriggerWoL(mac, label) {
  try {
    await fleetCloudPost('/api/wol', { mac });
    await showModalAlert('Wake-on-LAN Enviado', `Pacote mágico enviado para ${label} (${mac}).`, '⚡');
  } catch (err) {
    await showModalAlert('Erro no WoL', err.message, '⚠️');
  }
}

async function fleetTriggerUpdate(id, label) {
  try {
    await fleetCloudPost('/api/update-peers', { peer_id: id });
    await showModalAlert('Atualização Solicitada', `Comando de auto-update enviado para ${label}.`, '⬆️');
  } catch (err) {
    await showModalAlert('Erro no Auto-Update', err.message, '⚠️');
  }
}

async function fleetTriggerPower(id, label, hasPwd, action) {
  const pwd = await resolveFleetPassword(id, hasPwd, action === 'reboot' ? 'Reiniciar PC Remoto' : 'Desligar PC Remoto');
  if (pwd === null) return;
  try {
    await fleetCloudPost('/api/power', { target_id: id, action, password: pwd });
    await showModalAlert('Comando Enviado', `Comando "${action}" enviado para ${label}.`, action === 'reboot' ? '🔄' : '⏻');
  } catch (err) {
    await showModalAlert('Erro de Energia', err.message, '⚠️');
  }
}

async function fleetToggleBlock(id, block) {
  try {
    await fleetCloudPost('/api/block', { peer_id: id, block });
    await loadFleetTab(false);
  } catch (err) {
    await showModalAlert('Erro ao Bloquear/Desbloquear', err.message, '⚠️');
  }
}

async function fleetToggleBlockInput(id, label, hasPwd, block) {
  const pwd = await resolveFleetPassword(id, hasPwd, block ? 'Travar Entrada Física' : 'Destravar Entrada Física');
  if (pwd === null) return;
  try {
    await fleetCloudPost('/api/block-input', { target_id: id, block, password: pwd });
    await loadFleetTab(false);
  } catch (err) {
    await showModalAlert('Erro ao Controlar Entrada', err.message, '⚠️');
  }
}

async function fleetKickPeer(id) {
  try {
    await fleetCloudPost('/api/kick', { peer_id: id });
    await loadFleetTab(false);
  } catch (err) {
    await showModalAlert('Erro ao Encerrar', err.message, '⚠️');
  }
}

async function connectFromFleet(targetId, isPasswordless) {
  isFileManagerOnlyMode = false;
  let pwd = '';
  if (!isPasswordless) {
    const entered = await resolveFleetPassword(targetId, true, 'Senha de Acesso');
    if (entered === null) return;
    pwd = entered;
  }
  const idInput = document.getElementById('target-id');
  const pwdInput = document.getElementById('target-pwd');
  if (idInput) idInput.value = targetId;
  if (pwdInput) pwdInput.value = pwd;
  switchTab('client');
  connectToRemote();
}



