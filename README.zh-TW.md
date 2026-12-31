<div align="center">

<img alt="Nestbox" src="brand/svg/nestbox-logo-light.svg#gh-light-mode-only" width="420">
<img alt="Nestbox" src="brand/svg/nestbox-logo-dark.svg#gh-dark-mode-only" width="420">

<br><br>

[![Release](https://img.shields.io/github/v/release/KitSprout/nestbox?label=release)](https://github.com/KitSprout/nestbox/releases/latest)
[![License: MIT](https://img.shields.io/github/license/KitSprout/nestbox?label=license)](LICENSE)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux-B9582B)](#安裝)
[![Claude Code](https://img.shields.io/badge/Claude%20Code-Remote%20Control-4A4540)](#在對話裡)

[English](README.md) | **繁體中文**

</div>

**為你列出的每個資料夾，讓 Claude Code Remote Control 持續運作。**

Remote Control 讓你從 Claude App 使用電腦上的 Claude Code 對話；Nestbox 讓它在每個資料夾持續執行，當掉、斷網或重開機後都會自動恢復。

<p align="center">
  🌐 <a href="https://kitsprout.github.io/nestbox/zh-TW/">網站</a> ·
  🚀 <a href="#快速開始">快速開始</a> ·
  📦 <a href="https://github.com/KitSprout/nestbox/releases/latest">下載</a> ·
  📖 <a href="docs/commands.md">指令</a> ·
  ⚙️ <a href="docs/settings.md">設定</a> ·
  🔔 <a href="docs/events.md">事件</a>
</p>

## 運作方式

- 清單上的資料夾以服務的方式執行，停止後會自動重新啟動，除非需要你處理。
- 它出現在手機 Claude App 的 Code、Devices、你的電腦底下，用的是你自己的 Claude 帳號。
- 主機入口是每台主機上 Nestbox 自己的資料夾，負責設定其他資料夾；在它的對話裡，每項變更都會先由 Claude Code 詢問你。

## 特色

- **自動恢復**：當掉、斷網或重開機後自動恢復；需要你處理時，`status` 會說明原因。
- **登入提醒**：登入到期前一週內提醒，到期前可從手機重新登入續期。
- **驗證過的更新**：Claude Code 每個新版本都先驗證，逐一切換服務，失敗就退回原版本。
- **由主機入口設定其他資料夾**：在手機上加入、停用、設定到期或移除資料夾。
- **每項一個指令，涵蓋整台主機**：生效中的設定、用量、對話及其上下文用量。
- **主機上的收件夾**：傳給資料夾的任務會留在收件夾，直到那裡的對話讀取它；哪些訊息自動送進對話，由你設定。
- **自己的指令**：[擴充功能（英文）](docs/extensions.md)為 Nestbox 增加指令，也為它的對話增加工具，能和對話互傳訊息，也能接收 Nestbox 的事件。

## 它不是什麼

- **不是 Claude Code 的替代品。** 它的對話是完整的 Claude Code，權限模式與沙箱照你自己的設定。
- **不會在你不知情時改設定。** 資料夾清單、啟動選項與它代寫的 Claude Code 設定，要你允許後才變更；工具改名的更新只會在你的權限規則裡，於舊名稱旁加上新名稱。
- **不是通知工具。** 它沒有自己的推播或郵件；你從狀態與事件得知狀況。擴充功能可以接收你允許的[事件（英文）](docs/extensions.md#events-of-nestbox)，再轉送出去。

它會為每個資料夾的服務加上它的工具、一份設定檔與啟動選項，並關閉那裡 Claude Code 自己的更新器；[限制（英文）](docs/limits.md)說明這帶來的影響。

## 為什麼不直接執行 `claude remote-control`？

- **它跟著終端機停止。** 它只在終端機開著時服務一個資料夾，停止後也不會有程式把它重新啟動。
- **Nestbox 讓它持續運作。** 清單上的每個資料夾都以服務執行，停止後會自動重新啟動。

## 安裝

```
curl -fsSL https://kitsprout.github.io/nestbox/install.sh | sh
```

請在終端機執行。它下載這台主機用的執行檔，對照 `SHA256SUMS` 檢查後執行 `nestbox install`；安裝會下載 Claude Code，過程中會要你登入 Claude。
`~/.local/bin` 不在 `PATH` 上時，安裝程式會告訴你開新的終端機（Linux 上是重新登入）是否就能使用 `nestbox`，或要把哪一行加到哪個啟動檔。

- **需要** macOS，或有 systemd 的 Linux（amd64 或 arm64），以及能使用 Remote Control 的 Claude 帳號。主機休眠時不會提供服務。
- **在 Mac 上**，要執行過 `nestbox autostart on`，資料夾才會在開機時啟動；Linux 由安裝程式設定好；你的帳號沒有權限時，它會說明要執行哪個指令。

<details>
<summary><b>手動安裝</b>：從 Releases 下載你的系統用的執行檔</summary>

1. 從[最新發行版](https://github.com/KitSprout/nestbox/releases/latest)下載這台主機用的 `nestbox_<version>_<os>_<arch>`（`darwin_arm64`、`darwin_amd64`、`linux_arm64` 或 `linux_amd64`）和 `SHA256SUMS`。
2. 檢查執行檔：`awk '$2 == "nestbox_<version>_<os>_<arch>"' SHA256SUMS` 印出的雜湊，必須和 `shasum -a 256 nestbox_<version>_<os>_<arch>`（或 `sha256sum`）的相同。
3. `chmod +x nestbox_<version>_<os>_<arch>`。在 macOS 上，用瀏覽器下載的檔案帶有隔離標記，Gatekeeper 會拒絕未簽署的執行檔：用 `xattr -d com.apple.quarantine nestbox_<version>_<os>_<arch>` 移除。
4. 在真正的終端機裡執行一次 `./nestbox_<version>_<os>_<arch> install`。之後可以刪掉下載的檔案。

</details>

主機入口的資料夾與其他安裝選項，見 [`nestbox install`（英文）](docs/commands.md#nestbox-install---entry-path---version-xyz)。

## 快速開始

1. 用上面的指令安裝；它會執行 `nestbox install`：

   ```console
   $ nestbox install
   Downloading Claude Code 2.1.345...
   nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry.
   Next: nestbox add <path>
   ```

2. 加入一個資料夾。加入代表信任這個資料夾和它底下的所有內容，所以會問一次：

   ```console
   $ nestbox add ~/git/journal
   Add ~/git/journal as journal, start its service and trust everything under it.

   Trust: the folder and everything under it, except git repositories nested in it. Sessions there can
     read, edit and run files; its hooks, MCP servers, permission rules and helper commands apply
     without asking
   Continue? [y/N] y
   journal is online in the Claude app: Code, Devices, this computer, journal.
   ```

3. 在手機打開 Claude App：依序選 Code、Devices、這台電腦、`journal`，寫下第一句話。

4. 查看主機狀態。每個資料夾都應該是 online；不是的話，`REASON` 會說明原因：

   ```console
   $ nestbox status
   studio  online  nestbox 0.2.0  Claude Code 2.1.345  login valid  zone +08:00

   FOLDER   STATE   SESSIONS  LAST ACTIVE       EVENTS  REASON
   entry    online  0         -                 -       -
   journal  online  1         2026-12-16 20:41  -       -
   ```

5. 列出對話，以及每個對話用掉的上下文：

   ```console
   $ nestbox sessions
   ADDRESS    TITLE            STATE  CONTEXT  CACHE  LAST ACTIVE
   journal/1  journal/1 hello  idle   45k      -      2026-12-16 20:41
   ```

   `journal/1` 是 `journal` 的第一個對話；指令、工具與其他對話都用這個位址指稱它。

| 指令 | 做什麼 |
| --- | --- |
| [`nestbox status`](docs/commands.md#nestbox-status-name--v) | 每個資料夾是否在線上，不在線上的原因 |
| [`nestbox add <path>`](docs/commands.md#nestbox-add-path---name-name---expires-time---expire-action-action---yes) | 把資料夾加進清單並啟動它的服務 |
| [`nestbox remove <name>`](docs/commands.md#nestbox-remove-name---now) | 把資料夾移出清單；它的檔案保留 |
| [`nestbox restart <name>`](docs/commands.md#nestbox-restart-name----all---now) | 等資料夾閒置後重啟它的服務 |
| [`nestbox sessions`](docs/commands.md#sessions) | 目前使用帳號的每個進行中的對話，以及它的上下文用量 |
| [`nestbox claude`](docs/commands.md#claude) | 在清單內的資料夾，用這個終端機開啟 Claude Code，並開啟 Remote Control |
| [`nestbox inbox`](docs/commands.md#inbox) | 等待中的訊息，以及每則接下來會怎樣 |
| [`nestbox events`](docs/commands.md#nestbox-events---all) | 需要你處理的事 |
| [`nestbox changes`](docs/commands.md#nestbox-changes---all) | 等你回答的變更 |
| [`nestbox settings`](docs/commands.md#settings) | 設定；用 `settings set` 開啟選單修改 |
| [`nestbox extensions`](docs/commands.md#extensions) | 已安裝的擴充功能；用 `extensions add` 加入一個 |
| [`nestbox update`](docs/commands.md#update) | 立即更新 Claude Code 與 Nestbox；`nestbox version` 顯示兩者的版本與更新的狀態 |

每個指令都接受 `--help`，除了 `nestbox claude` 也都接受 `--json`；`nestbox help` 列出日常指令，`nestbox help all` 列出其他指令。

## 在對話裡

- Nestbox 開的每個對話都有它的 [MCP 工具](https://kitsprout.github.io/nestbox/zh-TW/mcp/)：狀態、事件、設定、對話、用量與收件夾。
- 你在 Nestbox 之外自己開的對話，執行 `nestbox settings set plugin.by_hand on` 並確認後，在清單內的資料夾有其中大部分工具，在其他地方只有查詢。
- 可以在對話裡說明哪些訊息要進到那裡，例如「把 docs 傳來的訊息帶進來」；變更之前，Claude Code 會先問你。
- 沒有對話收下的訊息，以及需要你處理的事件，可以在你自己的回合裡顯示：設定 [`inbox.notice.way`（英文）](docs/settings.md#inboxnoticeway)與 [`events.notice.way`（英文）](docs/settings.md#eventsnoticeway)，預設關閉。
- 擴充功能的查詢在這些對話裡也是工具；它的動作則在你允許的地方才是；會收訊息的擴充功能，則用工具 `inbox_send` 傳訊息給它。
- 其他設定的變更，只有主機入口或終端機能提出；在對話裡，不論變更或還原，Claude Code 都會先問你。
- 在終端機上，`nestbox changes confirm <id>` 確認一項變更，`nestbox changes revert <id>` 還原一項已套用的變更。

## 解除安裝

[`nestbox uninstall`（英文）](docs/commands.md#nestbox-uninstall---purge)停止每個服務，收回它寫入的 Remote Control 同意與主機入口的信任，並保留 Nestbox 的資料（包括擴充功能）；加上 `--purge` 連資料與主機入口的資料夾一起刪除（原本就存在的資料夾只刪除 Nestbox 放進去的檔案）。
你的資料夾、對它們的信任設定、Claude Code 設定與登入都會保留。

## 文件

指令、設定、事件與 MCP 工具也放在[網站](https://kitsprout.github.io/nestbox/zh-TW/commands/)上，可以篩選查詢；[可以依名稱加入的擴充功能](https://kitsprout.github.io/nestbox/zh-TW/extensions/)也列在那裡。

- [指令（英文）](docs/commands.md)：每個終端機指令，以及它的選項與範例。
- [設定（英文）](docs/settings.md)：每個設定鍵，以及它的預設值、可用的值與意義。
- [JSON（英文）](docs/json.md)：其他程式用 `--json` 能從 Nestbox 讀到的內容，逐項說明。
- [MCP（英文）](docs/mcp.md)：對話能呼叫的每個 MCP 工具，以及確認方式與參數。
- [事件（英文）](docs/events.md)：每個事件代碼，以及需要你處理的該怎麼做。
- [擴充功能（英文）](docs/extensions.md)：自己寫擴充功能：說明檔、執行方式與發布方法。
- [設計擴充功能（英文）](docs/extension-design.md)：指令怎麼分、輸出什麼，以及被 Claude 呼叫時該怎麼表現。
- [限制（英文）](docs/limits.md)：在某些環境或 Claude Code 版本做不到的事，以及改用的做法。
- [內部操作（英文）](docs/operations.md)：指令與工具背後的每項操作。
- [開發（英文）](docs/development.md)：手動安裝、從原始碼建置、儲存庫結構與發行。
- [參與](CONTRIBUTING.zh-TW.md)：如何提出變更，以及 pull request 要具備什麼。
- [安全政策（英文）](SECURITY.md)：哪些版本會收到修正，以及如何私下回報安全漏洞。

## 授權

MIT；見 [LICENSE](LICENSE)。Nestbox 是獨立的工具，不是 Anthropic 製作的。
