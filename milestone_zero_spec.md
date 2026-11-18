# Milestone Zero — 可重現 Linux 開發與驗收環境

日期：2026-10-28（Asia/Taipei）  
狀態：已實作，WSL2 與 VM 驗收通過；詳見 [M0 evidence](docs/milestones/m0-evidence.md)。  
依據：[主規格 v0.1](go_container_runtime_spec_v0.1.md) 的 M0 與執行環境政策。  
後續文件：[Milestone One](milestone_one_spec.md)，保留供 M0 之後使用。

## 1. 目標

建立一套可重現的 Linux 開發環境，讓後續 namespace、rootfs 與 cgroup 實驗有可信的測試基線。完成後，同一份原始碼、固定依賴與測試入口，能先在 WSL2 開發驗證，再移到使用者提供的專用 VM，透過 SSH 重建並驗收。

M0 交付環境、專案骨架、doctor、測試素材及測試入口；不實作容器 `run`、re-exec、容器生命週期或資源限制功能。

## 2. 開發與正式驗收流程

1. 在 WSL2 內建立 Linux 工作副本，安裝固定 toolchain 與開發依賴。
2. 在 WSL2 執行 build、無特權測試、環境探測與 smoke，保存實際結果。
3. WSL2 缺少必要能力時，doctor 顯示具體缺項；仍可完成不依賴該能力的開發，但不能將失敗項目標成通過。
4. 使用者開好專用 Linux VM、提供 SSH 資訊後，在 VM 套用相同 provisioning 流程並重新 build、執行 smoke。
5. VM 全數通過驗收矩陣後，才將 M0 標記完成。

尚未提供 VM 時，交付狀態為「WSL 開發環境已驗證／部分通過，VM 待驗收」，不得預填 VM 證據。

Windows 用於編輯與管理專案；Linux 編譯與執行測試在 WSL2 內進行。建議 Linux 工作副本與測試 rootfs 放在 WSL Linux filesystem；文件提供從目前 Windows 專案同步或取得工作副本的方式。Rootfs 不放在 Windows 掛載目錄，以免檔案權限與 symlink 語意干擾驗收。

## 3. 環境基線與版本固定

| 項目 | 規格 |
| --- | --- |
| 開發環境 | WSL2 Linux amd64，建議 Ubuntu 24.04 LTS |
| 正式驗收 | 專用 Linux amd64 VM，Ubuntu 24.04 LTS，kernel 6.8 或更新且通過 doctor |
| 權限 | Build／單元測試使用一般使用者；環境探測中的特權測試使用 root |
| Cgroup | v2 unified hierarchy，cpu／memory／pids controllers 可用 |
| Cgroup 管理 | 專案專用 subtree；由 provisioning 安排可管理權限，與 systemd 管理責任一致 |
| Go | 實作時選定一個仍受維護的 stable patch，固定於工具鏈清單與開發文件 |
| BusyBox | 固定 linux/amd64 static binary 的版本、來源 URL 與 SHA-256 |
| Runtime 依賴 | Go stdlib；確有需要時加入固定版本的 `golang.org/x/sys/unix` |

交付 `toolchain.lock.json` 或等價的單一機器可讀清單，保存 Go／BusyBox 的精確版本、架構、下載來源與 SHA-256；使用 `go.mod`／`go.sum` 固定 Go modules。版本不可只寫 `latest`，checksums 不可留 placeholder。來源選定與實作時須核對官方資料；本規格不先猜定版本或 digest。

## 4. Provisioning 契約

提供有文件的腳本或明確步驟，涵蓋：

- 安裝固定 Go toolchain、make 與實際需要的 Linux 工具。
- 取得並驗證 BusyBox，建立測試 rootfs。
- 建立專案專用 cgroup subtree，說明 parent、controller 啟用方式與權限；若由 systemd 管理，提供對應設定與套用步驟。
- 說明重新登入、service reload 或重開機等必要步驟，並在之後重新驗證。
- 記錄安裝位置、專案擁有的資源與移除方式。

Provisioning 由開發者明確執行；一般 build、doctor 與 smoke 不自動安裝套件、修改 systemd、掛載 host cgroup hierarchy 或改寫全域設定。重跑 provisioning 不得重複建立資源或覆寫使用者無關設定。

VM 尚未提供時，先交付可 review 的 provisioning 與操作文件；VM 實際執行結果列為待驗收。

## 5. Doctor CLI 契約

```sh
./bin/gocontainer doctor --scope bootstrap
sudo ./bin/gocontainer doctor --scope core --cgroup-parent /path/to/project-subtree
```

- `doctor` 預設 scope 為 `core`；`bootstrap` 與 M1 文件保持一致。
- `--cgroup-parent` 在 core scope 必填，接受明確的絕對路徑；不猜測或直接接管任意 systemd 群組。Bootstrap scope 不接受這個參數。
- 每項輸出包含檢查名稱、pass/fail/info、觀察值與失敗原因；總結指出 scope 與未涵蓋項目。
- 支援 `--format json`，輸出具 `schemaVersion` 的檢查結果，供 smoke 與 evidence 使用；預設為可讀文字。
- 通過回 `0`、CLI 參數錯誤回 `2`、前提不足或探測失敗回 `125`。
- 單項特權探測預設最多 5 秒，doctor 整體預設最多 30 秒；逾時也必須清理自己建立的程序與資源。
- 平台、架構、權限等前置條件不滿足時，停止依賴它們的探測，明示未執行原因；總結果仍為失敗。
- Go toolchain 是 build 前提，已編譯的 doctor 不要求 host 額外安裝 Go；build 版本可嵌入 binary，完整工具鏈資訊由環境紀錄收集。

### Scope 檢查表

| 檢查 | bootstrap | core |
| --- | --- | --- |
| Linux、amd64、root 身分 | 必須 | 必須 |
| Kernel release 與 `/proc` 可用性 | 必須 | 必須；確認正式 VM 基線 |
| PID／UTS／mount／IPC namespace 建立能力 | 必須 | 必須 |
| 在短命 mount namespace 中設定 private propagation | 必須 | 必須 |
| Cgroup v2 unified hierarchy、指定 parent 屬於 cgroup2 | 不檢查 | 必須 |
| cpu／memory／pids 可用且可供 leaf 使用 | 不檢查 | 必須 |
| 專用 subtree 可建立、設定及移除測試 leaf | 不檢查 | 必須 |
| memory.swap.max 支援情況 | 不檢查 | 明示支援／不支援 |

Bootstrap scope 通過只表示 M1 前置能力可用，不能等同完整 core doctor 通過。Root 身分也不能取代實際能力探測。

### Cgroup 探測邊界

Doctor 先檢查 provisioning 是否已準備好指定 parent；缺少 controller 啟用或權限時回報修正方向，不自行改寫 parent 的 `cgroup.subtree_control`。

在 parent 下建立唯一命名的短命 leaf，使用專案自有的有界 helper 驗證加入程序及寫入／讀回 `cpu.max`、`memory.max`、`pids.max` 的能力，再終止並 wait helper、移除 leaf。使用足以讓 helper 正常執行的限制；不做 OOM、fork 壓力或 CPU 效能驗收，這些屬 M5。

支援 `memory.swap.max` 時，在測試 leaf 驗證可寫入及讀回 `0`；不支援時明示，不能回報該能力已通過。沿用主規格，缺少 swap 支援本身不阻擋其他 M0 項目，但未來要求 swap 限制的設定不得靜默忽略。

不得移動目前 shell、doctor 本身或其他程序進入測試 leaf。清理失敗時回報失敗與殘留資源的確切路徑，保留供診斷；只清理本次建立且確認擁有的資源。

## 6. 固定測試 Rootfs

提供 `make rootfs` 或等價腳本，從已驗證的 static BusyBox 建立同架構測試素材：

- `/bin/busybox` 與固定清單的 applet symlinks，至少含 `sh`、`echo`、`cat`、`sleep`、`ps`、`hostname`、`ls`。
- 空目錄 `/proc`、`dev`、`tmp`；此時不掛載 filesystem、不建立 device nodes。
- Manifest 記錄 BusyBox checksum、檔案與 symlink 目標；驗證無絕對 host 路徑的 symlink。
- Rootfs 只包含測試所需內容，不複製 host 憑證、DNS 設定、token 或整個 `/etc`。

下載到 staging，SHA-256 不符即失敗，不發布可用 rootfs；失敗時保留原有有效版本。重跑能從相同輸入得到相同內容。驗證架構與 static binary 特性，並在 Linux 直接執行 BusyBox 基本命令確認素材可用；此項不代表已完成 rootfs 隔離或 M2。

下載與 build 階段可使用網路；素材與依賴準備好後，smoke 不依賴 registry 或額外下載。

## 7. Build 與測試入口

| 命令 | 契約 |
| --- | --- |
| `make setup` | 顯式準備固定工具與素材；文件列出需 root 的步驟 |
| `make build` | Linux 一般使用者可 build，輸出 `bin/gocontainer` |
| `make check` | 檢查 gofmt、go vet、無特權單元測試 |
| `make rootfs` | 驗證 BusyBox 並產生測試素材 |
| `make integration` | 執行 doctor 與環境特權測試；明確要求 root 與 cgroup parent |
| `make smoke` | 單一入口完成 build、check、素材驗證、core doctor 與 M0 最小整合驗收 |

Make targets 使用一致的設定方式傳入 cgroup parent，例如 `CGROUP_PARENT`；不得依賴機器專屬硬編碼路徑。`make smoke` 由一般使用者啟動，只有特權子步驟使用 sudo；非互動環境缺少 sudo 授權時應明確失敗。

Smoke 中缺少能力或素材不能以 skip 當成功。所有特權案例有外層 watchdog，結束後比對自己建立的 child、mount 與 cgroup 資源是否清除。

無特權測試涵蓋參數解析、檢查結果分類、JSON 契約與可注入的 filesystem／probe 錯誤。特權測試驗證真實環境；不為低影響的目錄或文件布局建立鏡像測試。

## 8. 驗收矩陣

| ID | 案例 | 通過條件 |
| --- | --- | --- |
| M0-01 | 全新 VM 重建 | 依文件完成 provisioning、build 與 smoke，無未記錄的手動修補 |
| M0-02 | 版本固定 | Toolchain、BusyBox、Go modules 的版本與完整性資訊可追溯 |
| M0-03 | WSL 開發流程 | WSL 可 build 與執行 check；特權能力結果如實記錄 |
| M0-04 | Core doctor 正例 | 所有必要檢查通過，輸出實際 parent、controller 與環境資訊 |
| M0-05 | 非 root | 特權 doctor 回 125，明確指出身分不足，無副作用 |
| M0-06 | 非 Linux／不支援架構 | Go CLI 可在支援的 host build 目標中回報 unsupported；平台專屬程式正確分檔；不可執行目標以編譯檢查與可注入平台測試驗證 |
| M0-07 | Controller 缺少 | 在受控 fixture／隔離測試 parent 下缺少必要 controller 時明確失敗 |
| M0-08 | Subtree 唯讀／不可管理 | 明確失敗且指出路徑與原因，不降級、不改動 host 全域階層 |
| M0-09 | Namespace／mount 探測失敗 | 有界失敗並回收 probe child，host hostname 與 mounts 不變 |
| M0-10 | Checksum 錯誤 | 拒絕錯誤 BusyBox，不啟用半成品 rootfs，不破壞既有有效素材 |
| M0-11 | Rootfs 重建 | 兩次重建的內容 manifest 相同，BusyBox 基本命令成功 |
| M0-12 | Probe 中斷／逾時 | 終止 helper、wait 並移除測試 leaf；無法清理時明示失敗 |
| M0-13 | 重複執行 | 連續 10 次 doctor 後，無本次探測遺留的程序、mount 或 cgroup |
| M0-14 | 單一 smoke 入口 | 一個命令完成 M0 檢查並產生真實報告；任一必要項失敗則整體失敗 |

負案例不得為了製造缺項而停用 host 必要 controllers 或修改系統全域掛載。唯讀與 controller 缺項案例以隔離 fixture 加上可行的真實特權案例驗證；報告區分模擬與實機證據。

## 9. 建議交付物

```text
go.mod / go.sum（有外部 module 時）
toolchain.lock.json
cmd/gocontainer/                  CLI 與 doctor 入口
internal/doctor/                 環境檢查、結果模型、短命 probe
scripts/                        Setup、rootfs 與 smoke 工具
tests/integration/               M0 特權驗收
testdata/                       Manifest／fixture；生成的大型素材不進版控
docs/development.md              Windows → WSL → VM SSH 操作流程
docs/environment.md              固定版本、cgroup provisioning 與資源移除方式
docs/milestones/m0-evidence.md    驗收矩陣與實際輸出
Makefile
README.md
```

目錄可依實作調整，不建立空 abstraction。忽略 build outputs、下載 cache、生成 rootfs 與本機秘密；版本清單、腳本及可重建 manifest 納入版控。

Evidence 至少保存：環境類型、distribution、架構、kernel、Go／BusyBox 版本與 checksum、專案 revision（若有 Git）、時間、執行命令、doctor JSON、mount／cgroup 基線與各案例結果。環境報告只收集必要資訊，不整份匯出環境變數，不保存 SSH 私鑰。

## 10. 完成定義

- WSL 開發流程可重現，所有可執行檢查已有真實結果。
- 已交付固定版本清單、provisioning、doctor、rootfs 素材流程、測試與單一 smoke 入口。
- 無特權檢查與正式 VM 的 M0 驗收矩陣全部通過；限制與 swap 支援情況已記錄。
- 探測失敗能指出缺少什麼、如何修正；成功與失敗都不留下專案測試資源。
- 文件說明 kernel 提供的環境能力、工具實際驗證的範圍，以及可推翻環境可用假設的負案例。
- M0 完成後，再依保留的 M1 spec 開始 namespace bootstrap 功能。

本文件最初作為開發規格；實作後的環境、驗收輸出與範圍以 [M0 evidence](docs/milestones/m0-evidence.md) 為準。
