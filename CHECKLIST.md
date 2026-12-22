# RemoteAccess — Checklist Pré-Build & Pré-Commit

Checklist consolidado de todos os recursos e invariantes do projeto para evitar regressões antes de qualquer novo build ou commit.

## 1. Binário, Ícone, Serviço e Ciclo de Vida
- [ ] **Ícone nativo `#1` e ordem 256→16px** (`winres/winres.json`, `cmd/remoteaccess/rsrc_windows_*.syso`, `ExtractIconExW` em `internal/tray/tray_windows.go`).
- [ ] **System Tray no Windows**: `tray_windows.go` ativo; em modo `RemoteAccessService` (`SYSTEM`), `spawnUserTrayCompanion` (`-tray-only`) rodando no contexto do usuário com permissão `RX` no `.exe` de `C:\Program Files\RemoteAccess\`.
- [ ] **Instância única e UAC**: mutex `Local\RemoteAccess_SingleInstance_Mutex` com retry (3s) e takeover limpo; elevação UAC (`-elevate`) e instalador/desinstalador (`-install` / `-uninstall` em 2 estágios).
- [ ] **Auto-Update (`internal/updater`)**: `/api/version` com SHA-256, `/download/RemoteAccess.exe`, substituição segura (`.old` + reinício `--no-browser`), retry pós-sessão e `update_error` em `/api/host-info`.
- [ ] **Xeon Linux (`remoteaccess-xeon.service`)**: Hook LightDM (`xhost +SI:localuser:victor` em `display-setup-script` + `session-setup-script`) garantindo captura X11 **antes do login**, e elevação pontual via Polkit (`pkexec` + socket `0600`).

## 2. Rede, Sinalização e Segurança
- [ ] **Cloud Relay & Backoff**: `cloudSignalingLoop` com backoff exponencial + jitter (`4s → 60s`) para evitar `429` no Cloudflare.
- [ ] **Autenticação e Rate-Limit**: senha fixa (`ConstantTimeCompare`), acesso assistido (`ActionIncomingRequest` + timeout 45s), liberação local temporária **sem senha por 1 min** (`#btn-host-passwordless` / `/api/host-passwordless`), rate-limit em `HandleAuth`, `ActionConnect` e `POST /api/power`.
- [ ] **P2P Puro e Resiliência**: zero vídeo no servidor (WebRTC DataChannel direto), grace period ICE (`20s`), watchdog (`90s`) e timeout de inatividade (`120s` apenas em fallback relay).
- [ ] **Bloqueio de auto-conexão** (`TargetID == HostID` rejeitado) e **soberania do Host** (`#btn-host-control-toggle`).

## 3. Vídeo, Áudio, Entrada e Controles Remotos
- [ ] **Captura sem tela preta** (`attachThreadToInputDesktop()` + `SRCCOPY | CAPTUREBLT` no Windows; X11 no Linux) e **backpressure guard** (`BufferedAmount() > 256*1024`).
- [ ] **Monitores múltiplos permanentes** (`[ 🖥️ 1 ] [ 🖥️ 2 ] [ 🌐 Ambas ]`, `Ctrl+Alt+M`, nunca `display: none`).
- [ ] **Trava de teclado/mouse local do cliente (`BlockLocalInput`)**: hooks `WH_KEYBOARD_LL`/`WH_MOUSE_LL` fixados com `runtime.LockOSThread()`, botão `#btn-block-input` (Desktop) e `#btn-viewer-block-input` (Web).
- [ ] **Teclado físico, Win key e Unicode**: `AutoUnstickModifiers`, `ReleaseAllModifierKeys()` ao sair, `VK_LWIN`/`VK_RWIN` com `navigator.keyboard.lock`, `KEYEVENTF_UNICODE`, e atalho de emergência (`Shift+Esc` / `Ctrl+Shift+Q`).
- [ ] **Produtividade**: transferência de arquivos P2P (drag & drop + gerenciador dual-pane), clipboard Win32 bidirecional, áudio WASAPI 48kHz (`🔇/🔊`), modo Cortina (`🕶️` / `WDA_EXCLUDEFROMCAPTURE`), Auto-Lock ao sair (`🔓`) e chat flutuante sem duplicação.

## 4. Interface (Desktop App & Dashboard HTML)
- [ ] **Janela Desktop**: limite mínimo `540x580` (`style.css` / `app.js`).
- [ ] **Dashboard HTML (`internal/signaling/web/dashboard.html`)**: sem barra de rolagem horizontal na tabela nem no `<header>`, badges de versão (`v1.0.0` / `legado`), badge `🔓 Livre (XXs)`, botões diretos `🔄` Reiniciar e `⏻` Desligar (exigindo senha do PC), botão `📥 Baixar .EXE` e `🔄 Atualizar PCs`.
- [ ] **Dock Toolbar do Web Viewer**: contida (`max-width: calc(100vw - 24px)`), ícones compactos (`@media (max-width: 1750px)` / `900px`) sem cortar Host ID nem `[ ✕ Sair ]`.

## 5. Verificação Obrigatória (Automatizada)
Execute antes de cada commit/build:
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\precommit_check.ps1
```
