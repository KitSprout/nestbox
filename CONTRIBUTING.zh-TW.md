# 參與 Nestbox

[English](CONTRIBUTING.md) | 繁體中文

如何對 Nestbox 提出變更，以及 pull request 在合併前要具備什麼。儲存庫的結構、建置與發行方式寫在
[docs/development.md](docs/development.md)；本文件只引用，不重複。

## 開始之前

- **一個 pull request 一項變更**，各自一個分支，合併進下一版的分支 `feat/<版本>`（例如 `feat/0.2.1`）；該版完成後，再以一個
  pull request 合併進 `main`。由擁有者審查與合併；合併不會發行任何版本。
- **先開 issue**：新的指令、選項、設定或行為變更，先在 issue 裡談定形式，再寫程式。
- **回報錯誤**時寫出 `nestbox version`、作業系統、Claude Code 版本、執行的指令、它印出的內容與預期的結果。有幫助時貼上
  `nestbox status -v` 或 `nestbox events`，主機名稱、資料夾名稱與路徑換成虛構的。
- 安全問題不要開 issue 回報，請見 [SECURITY.md](SECURITY.md)。

## 建置與測試

需求：Go（`go/go.mod` 指定的版本）；Linux 那一輪需要 Docker。

    cd go && go build -o ../build/nestbox .     # 程式本身
    cd tools/gate && go run . auto              # 每項檢查，只跑這次變更選出的測試
    cd tools/gate && go run . all               # 每項檢查與每個測試，包含整合層
    cd tools/gate && go run . all --no-race     # 同上，但不跑 race 那一輪（GitHub Actions 會跑）
    cd tools/gate && go run . all --linux       # 在 Linux 容器裡再跑一次

gate 是變更的判準：每個步驟都通過才以 0 結束。它的步驟（macOS 與 Linux 的建置與 vet、匯入分層、時鐘套件以外不呼叫真實時間、
宣告、log 呼叫、公開文字規則、測試與時間預算）寫在 [tools/gate/README.md](tools/gate/README.md)。開發時跑 `gate auto`，送出
pull request 前跑一次 `gate all`；變更碰到只在 Linux 的程式碼、系統服務或建置時，也跑 `gate all --linux`。

其他部分變更時的檢查：

| 部分 | 檢查 |
| --- | --- |
| `scripts/`（發行與安裝腳本） | `sh tests/release/test-release.sh` 與 `sh tests/release/test-install.sh` |
| `site/`，或 `docs/commands.md`、`events.md`、`settings.md`、`mcp.md` 的格式 | `python3 tests/site/test_site.py`；照 [docs/development.md](docs/development.md#the-product-page) 建置，打開兩種語言的頁面 |
| 怎麼查出一個 Claude Code 版本能做什麼（`go/internal/claudecheck`）、資料夾的信任記在哪裡（`go/internal/claudecli/trust.go`、`go/internal/claudetext/trust.go`、`go/internal/fsx/trustkey.go`），或有新的 Claude Code 版本 | `cd go && NESTBOX_REAL_CLAUDE=<claude 的完整路徑> go test -count=1 ./internal/claudecli ./internal/claudecheck -run RealClaude`；多個路徑以冒號分隔；它用自己的家目錄，不需要登入 |
| `tools/livecheck/` | `cd tools/livecheck && go test ./...` |
| `tools/perf/` | `cd tools/perf && go test ./...` |
| `tools/report/` | `cd tools/report && go test ./...` |
| `.github/workflows/rerun-unstarted.yml` | `sh tests/ci/test-rerun.sh` |
| `examples/extensions/` | 在 `notes/` 和 `jobs/` 跑 `sh tests/test.sh`；在 `post-report/` 跑 `python3 tests/test_post_report.py`；在 `relay/` 跑 `python3 tests/test_relay.py`；在 `sample/` 跑 `uv run python -m unittest discover tests`，沒有 uv 時跑 `python3 -m venv .venv && .venv/bin/python -m pip install -r requirements.txt && .venv/bin/python -m unittest discover tests` |

`tools/livecheck/` 也是在 Mac 上對真正的 Claude Code 與 launchd 做的實機檢查，手動執行；送 pull request 不需要它。`cd tools/perf && go run .` 約一分鐘比較程式與上一次發行的
速度：變更可能讓 hook 或指令變慢時執行。`cd tools/report && go run .` 產生一頁報告，說明 Nestbox 在你的主機上運作得如何。

### GitHub Actions 跑什麼

每個合併進 `main` 或 `feat/<版本>` 分支的 pull request，與每次推送到 `main`：在 Linux 上跑 gate 的 `build`、`imports`、`time`、`definitions`、
`logging`、`text` 步驟、gate、`tools/perf/` 與 `tools/report/` 自己的測試、網站建置的測試；在 Linux 上跑開啟 race 的單元測試、整合層、livecheck 自己的測試，以及 extension 範例的測試，合併進 `main` 的 pull request 與推送到 `main` 時也在 macOS 上跑；發行與安裝腳本的測試在 Linux 上跑；改動的檔案若全是根目錄文件（README、CONTRIBUTING、SECURITY、LICENSE）、`brand/` 或 `site/` 底下的檔案、
或 pull request 範本，這幾項測試就略過。
gate `tests` 步驟的時間預算在那裡不判定，因為它是依開發機設定的；Linux 容器那一輪留給 gate。
race 那一輪和整合層的 `go test` 引數都向 gate 取得（在 `tools/gate`：`go run . goargs race`、`go run . goargs integration`）。GitHub 沒有機器可用而未啟動的 macOS 工作會自動重跑，連同第一次最多三次。`govulncheck` 每週檢查一次程式的
模組。

## 變更要一起更新什麼

變更碰到的東西，都在同一個 pull request 裡更新：

- **測試。** 行為變更要附上顯示它的測試。測試用注入的時鐘，不用真實時間（gate 的 `time` 步驟）；會啟動行程的測試用替身
  Claude Code（`go/internal/fakeclaude`、`go/cmd/fakeclaude`），從不用真的。只有一個測試會問真的 Claude Code：資料夾的信任記在哪裡（見上表）；沒有指定執行檔時略過。
- **help**：新增、改名、移除指令，或選項有變時更新。`nestbox help all` 和各指令自己的 help 跟著宣告走；`go/internal/cli/help.go`
  裡手寫的是日常指令清單、`help all` 的順序（`allOrder`）和引數的說明（`argDocs`）。gate 和 GitHub Actions 都會跑的
  `TestTheHelpFollowsEveryDeclaredCommand`，在指令漏列、沒有範例、或指令形式與選項不一致時會失敗。
- **參考文件**：`docs/` 裡的 `commands.md`、`settings.md`、`events.md`、`mcp.md`、`json.md`、`operations.md`、`limits.md`
  由程式的宣告產生，不要手動編輯；產品頁的指令、設定、事件與 MCP 頁由其中四份轉換而成。改 `go/` 裡的宣告，再重新產生並檢查差異：

      cd go && NESTBOX_WRITE_DOCS=1 go test -count=1 ./internal/app -run TestTheReferenceDocumentsAreCurrent

  沒有 `NESTBOX_WRITE_DOCS=1` 時，同一個測試會在文件與宣告不一致時失敗。
- **預期輸出**：`go/internal/app/testdata/` 裡的 `everyday/` 是手寫的，隨指令的輸出一起改；`views/` 用
  `NESTBOX_WRITE_VIEWS=1` 從一次執行重新寫出；`answers/` 是查詢的 JSON，用 `NESTBOX_WRITE_ANSWERS=1` 重新寫出。都寫在 [docs/development.md](docs/development.md#expected-outputs)。
- **README 與產品頁。** `README.md` 與 `README.zh-TW.md` 一起改，改在同一處，用同樣的指令、選項與路徑；產品頁的
  `site/content.json` 與 `site/content.zh-TW.json` 也一樣。參考頁的中文在 `site/` 的 `commands.zh-TW.json`、`events.zh-TW.json`、
  `settings.zh-TW.json` 與 `mcp.zh-TW.json`；英文有變動的句子，建置網頁時會列出來。不會寫中文的話，改英文，並在 pull request 裡說明。
- **`docs/development.md`** 是手寫的，結構、建置或發行方式改變時更新它。
- **`docs/extensions.md`** 和 **`docs/extension-design.md`** 是手寫的，擴充功能說明檔的內容、執行方式或發布方式改變時更新它。
- **範例擴充功能的 `docs/commands.md`** 是手寫的，它的指令或設定改變時更新它。

## 公開文字

這個儲存庫裡的一切都是公開的，commit 訊息也是。

- **英文**，中文 README、本文件的中文版與產品頁的中文文字除外。Nestbox 印出的內容在每台機器上都是英文。
- **只寫現況。** 不寫規劃或歷史；README 不寫版本號。產品頁上還沒做好的東西標「規劃中」。
- **名稱。** 「Nestbox」是產品，`nestbox` 是指令；指令、選項、設定鍵與路徑用程式碼格式，不翻譯。
- **不寫內部參照，不放個人資料。** 不引用私人筆記、討論或審查；不寫人名、電子郵件、主機或機器名稱、家目錄路徑或金鑰，範例與
  測試資料也一樣（用虛構的名稱與 `/Users/you`）。

`tools/check-public.sh` 守著這些規則：它掃描每個會被 commit 的檔案，加上 `--commits origin/main..HEAD` 時掃描你的 commit
訊息（gate 的 `text` 步驟兩者都跑）。預期會命中的內容，例如中文檔案裡的中文，連同原因列在 `tools/check-public.allow`。要連你自己
的名字或帳號一起抓，把 Perl 正規表示式一行一個放進 `.git/info/check-public-personal`，這個檔案從不會被 commit。

## Commit 與 pull request

- commit 的標題是一句平實的英文，用程式做什麼的說法講改了什麼（例如「A failed first probe at start is tried again soon」），
  不加類型前綴，句尾不加句點。內文約 72 欄換行，標題沒說清楚時說明原因。每個 commit 都要能建置。
- pull request 依範本寫出改了什麼、為什麼、跑了哪些檢查、更新了哪些文件，以及發行說明要寫什麼。
- 變更由 AI 助理撰寫或主導時，commit 以 `Co-Authored-By:` trailer 註明。開 pull request 的人要讀過、跑過其中的內容，並為它負責。
- 不要在任何地方設定版本號：發行流程在建置時設定（見 [發行](docs/development.md#releases)）。
