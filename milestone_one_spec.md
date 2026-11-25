# Milestone One — Re-exec 與 Namespace Bootstrap

日期：2026-10-28（Asia/Taipei）  
狀態：已實作並通過 WSL2／VM 驗收，見 [M1 evidence](docs/milestones/m1-evidence.md)。  
依據：[主規格 v0.1](go_container_runtime_spec_v0.1.md) 的 M1、程序模型與 Go 實作限制。

## 1. 目標與交付界線

以 Go 實作第一個能在 Linux 執行的 `gocontainer run`：parent 透過 re-exec 啟動 child，在新的 PID、UTS、mount、IPC namespaces 中完成 bootstrap；child 必須等 parent 明確放行後才能執行指定指令。初始化失敗、通訊中斷或逾時時，parent 必須回報原因、回收 child 並結束。

本階段交付的是 namespace bootstrap 實驗版，尚不能稱為完成的容器隔離環境。Payload 使用 host filesystem 與 network，可存取執行者權限允許的 host 資源；只執行專案自有的可信測試指令。

## 2. 開發與驗收環境

開發流程依序為：

1. 在 WSL2 Linux distribution 內編譯、執行單元測試與特權整合測試。
2. WSL 測試通過後，整理測試腳本、環境紀錄與執行結果。
3. 使用者提供專用 Linux VM 與 SSH 連線資訊後，在 VM 重新 build 並執行同一組測試。
4. VM 全數通過才標記 M1 正式完成；在此之前標記「WSL 通過，VM 待驗收」。

基線為 Linux amd64、rootful、WSL2；VM 沿用主規格的 Ubuntu 24.04 LTS、kernel 6.8 或更新且通過環境檢查。固定實際採用的 Go stable patch 版本並寫入開發文件，不在本文件預先猜定版本。

M0 已完成：本階段沿用固定 Go toolchain、build/test/smoke 入口、doctor、VM provisioning、BusyBox rootfs 與 cgroup subtree。M1 不重做 M0；完整 smoke 同時重跑 M0 回歸案例。

## 3. 必做與延後項目

| 本階段必做 | 後續里程碑 |
| --- | --- |
| `run` 與內部 bootstrap re-exec 入口 | 獨立 host monitor、背景執行 |
| PID／UTS／mount／IPC namespaces | network／user namespaces |
| Child setup、ready/start barrier、exec 結果回報 | 跨命令 create/start/state/stop/delete |
| Mount propagation 設為 private | rootfs、chroot／pivot_root、容器 `/proc`、`/dev` |
| 明確 timeout、錯誤與 child 回收 | 完整 PID 1 supervisor、signal forwarding、orphan reaping |
| 不繼承 host 環境變數的 payload env | cgroup、UID/GID 切換、完整 capabilities／seccomp |
| NNP／capability 套用順序的技術 spike 與 ADR | 正式安全策略與安全驗收 |

不提前建立尚無用途的 lifecycle、image、network 或通用 plugin abstraction。

## 4. CLI 契約

```sh
make build
sudo ./bin/gocontainer doctor --scope bootstrap
sudo ./bin/gocontainer run --hostname m1-demo -- /bin/echo hello
sudo ./bin/gocontainer run --hostname m1-demo -- /bin/sh -c 'exit 7'
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

- `run [--hostname NAME] [--setup-timeout DURATION] -- COMMAND [ARG...]`。
- Hostname 預設 `gocontainer`；拒絕空值、不合法值與超長輸入，規則與測試寫入 CLI 文件。
- `--setup-timeout` 預設 `5s`，必須為正值；涵蓋 child 啟動、setup、ready 到 payload exec 結果確認，不限制 payload 的正常執行時間。
- 指令必須是絕對路徑，至少有一個 argv；不透過 host shell 拼接或執行。
- Payload env 固定從 `PATH=/usr/bin:/bin` 起步，不繼承 host 的 token、proxy 或其他變數；M1 暫不提供 `--env`。
- Payload cwd 固定 `/`；stdin 使用 `/dev/null`，stdout/stderr 直接接 parent 的輸出，不提供互動式輸入或 PTY。
- Payload 正常結束回傳原 exit code；找不到指令回 `127`，找到但無法執行回 `126`；可觀察的 signal 結束採 `128 + signal`。
- CLI 輸入錯誤回 `2`；環境、bootstrap、協定、timeout 或 cleanup 錯誤回 `125`。清理失敗優先回報 runtime 錯誤，保留原 payload 結果供診斷。
- Runtime 診斷寫 stderr，包含失敗階段與底層原因；stdout 留給 payload。
- 內部 child 入口不作為公開 API；缺少有效 bootstrap FD／設定時直接拒絕執行。

`doctor --scope bootstrap` 只驗證 M1 所需條件：Linux、amd64、euid 0、`/proc` 可用、必要 namespace 建立能力與 private propagation 設定能力。探測須在短命 child 中完成並回收，不能修改 host namespace。明確列出 cgroup 等項目未在此 scope 驗證；其他未知 scope 報錯。

## 5. 程序與啟動協定

程序模型先維持兩個角色：

- Parent：CLI 驗證、建立 IPC、啟動 child、控制 barrier、讀取 setup／exec 結果及唯一的 child wait owner。
- Child：以 `/proc/self/exe` re-exec，在新 namespaces 初始化，等待放行，再以 payload 取代自身。Payload 因此是 namespace PID 1；完整 init supervisor 留給 M3。

執行順序：

1. Parent 驗證 CLI 與 M1 執行前提，建立控制通道及 exec-error 通道。
2. 使用 Go 支援的 process creation 路徑與 `SysProcAttr`，在 child 建立時指定四個 namespace；不先在 parent 呼叫 `unshare`／`setns`。
3. Child 驗證 bootstrap 輸入與 FD，將 mount propagation 設為 recursive private，再設定容器 hostname；任一步驟失敗即回傳結構化錯誤並退出。
4. Child 傳送 `READY`，表示 setup 完成；此時不得執行任何 payload 指令。
5. Parent 收到並驗證 `READY` 後傳送 `START`。測試 harness 可保留 barrier，以驗證尚未執行 payload。
6. Child 收到 `START` 後關閉不需繼承的 FD，嘗試 exec；失敗則透過 exec-error 通道回報階段、錯誤與對應 exit code。
7. Exec-error 寫端設定 close-on-exec。Parent 將協定、通道 EOF 與 child 終止結果合併判讀，區分 exec 失敗、正常執行及 bootstrap 異常；不將單純 `START` 或單一 EOF 當成充分的成功證據。
8. Parent 等待 child，回傳結果並關閉 IPC。啟動期間任何錯誤都走相同清理路徑。

協定使用有大小上限的明確 framing，例如每則最多 64 KiB 的 newline-delimited JSON；訊息帶版本與類型，拒絕未知版本、非法順序、超長與截斷訊息。Timeout 使用 deadline 或 context 驅動，不以 sleep 同步。

### 必須保持的不變條件

- Parent 的 namespace、hostname、mount propagation 不被改動。
- 在有效 `START` 前，payload marker 不得出現。
- 只有允許的 IPC FD 傳入 child；payload 不繼承控制／設定 FD。
- 任何啟動失敗後，不留存活 child、未回收直接子程序或測試建立的 mount。
- Parent 提早死亡時有 child 存活防護；採用的 parent-death 機制須處理啟動競態，並由實測證明。不可只依賴 parent 的 defer。
- 不在多執行緒 Go 程序以 raw fork/clone 後執行任意 Go 程式；不把 `LockOSThread` 當成整個 process 單執行緒的保證。

## 6. Namespace 驗證方式

M1 尚未掛載新的 `/proc`，因此不能用容器內 `ps` 的結果判定 PID 隔離，也不要求此時看不見 host process。

使用自有測試 helper 回報 `getpid()`、hostname 與必要識別資訊；parent／測試 harness 以 host PID 讀取 `/proc/<host-pid>/ns/{pid,uts,mnt,ipc}`，在 child 活著時與 parent 比較 inode。Helper 必須回報 PID 1，四種 namespace inode 必須不同。

Mount 驗證使用專用臨時目錄：child 在 private mount namespace 建立測試 tmpfs，parent 確認 host mount table 沒有新增該 mount；child 退出後確認沒有測試資源殘留。Host hostname 及 namespace identity 必須在測試前後一致。

## 7. 失敗處理

| 失敗情境 | 必須觀察到的行為 |
| --- | --- |
| 非 root、非支援平台、缺指令或非法 flags | 明確拒絕，不建立 payload |
| Namespace 建立失敗 | 顯示失敗階段及 OS 錯誤，回傳 125 |
| Setup 失敗 | 錯誤回傳 parent，marker 不出現，child 被回收 |
| Child 在 ready 前退出 | Parent 有界結束，回報 bootstrap 失敗 |
| Ready 或 exec 確認逾時 | 終止並 wait child，回報 timeout |
| Parent 在 barrier 階段退出／被 SIGKILL | Child 在測試期限內消失，payload 不執行 |
| 控制通道 EOF、錯序、截斷或超長訊息 | 拒絕協定，不啟動 payload，清理 child |
| Payload 不存在／不可執行 | 分別回傳 127／126，不能誤報成功啟動 |

故障注入只透過測試 harness 或測試專用建置入口提供，不加入公開 CLI 的一般使用流程。每個整合案例都有外層 watchdog，例如 15 秒，避免 runtime 自身 timeout 失效時卡住整套測試。

## 8. 驗收矩陣

| ID | 案例 | 通過條件 |
| --- | --- | --- |
| M1-01 | Build 與環境檢查 | Linux build 成功；doctor 列出環境與 M1 capability 結果 |
| M1-02 | Re-exec | 進入 child bootstrap；helper 回報 namespace PID 1 |
| M1-03 | Namespace identity | pid／uts／mnt／ipc inode 與 parent 全部不同 |
| M1-04 | Hostname | Child 是指定 hostname；host 前後不變 |
| M1-05 | Barrier | 等待 READY 後以同步握手確認 marker 不存在；START 後才建立 |
| M1-06 | Mount propagation | Child tmpfs 不出現在 host mount table；退出後無殘留 |
| M1-07 | 正常結果 | echo 輸出正確；exit 0 與 exit 7 原樣回傳 |
| M1-08 | Exec 失敗 | 不存在／不可執行檔分別得到 127／126 與原因 |
| M1-09 | Setup／協定故障 | 注入 setup 失敗、提前退出、EOF、錯序及非法訊息，全部有界失敗 |
| M1-10 | Timeout | 卡住 READY／exec 結果確認時，到期終止並回收 child |
| M1-11 | Parent 死亡 | READY 前及等待 START 時終止 parent，無存活 child 或 marker |
| M1-12 | FD／環境 | Payload 無控制 FD；host 測試用 sentinel env 未被繼承 |
| M1-13 | 重複執行 | 連續 20 次成功／失敗循環後，無 child 或 mount 殘留 |

只有與本 milestone 契約有關的測試列入必過項。Signal forwarding、shell job control、orphan reaping、跨命令操作及資源上限不在 M1 通過宣告內。

## 9. 技術 Spike 與 ADR

交付 `docs/adr/0001-bootstrap-and-exec.md`，至少回答：

1. Re-exec、FD 傳遞、barrier 與 exec-error 協定如何運作；如何區分 exec 失敗與 child 提前死亡。
2. 為何 M1 先讓 payload 成為 PID 1，以及對信號與子程序管理的已知限制。
3. Parent-death 防護、啟動競態與測試結果。
4. NNP／capabilities 未來在哪個階段套用；Go 多執行緒與 exec inheritance 的影響。
5. NNP 最小實驗：在隔離的 helper 路徑設定後 exec，確認最終 helper 可觀察的值；capability 最小實驗記錄 exec 前後的 Cap* 值、實際行為與尚未解決的問題。

Spike 用於驗證 M6 的可行路徑，不把實驗結果宣稱為完整權限隔離。若發現必須使用 pre-runtime helper／cgo，先寫 ADR 說明具體限制與選項，再決定實作方向。

## 10. 建議檔案與交付物

```text
cmd/gocontainer/                  CLI 與內部 re-exec dispatch
internal/bootstrap/              Namespace 啟動、IPC、barrier、wait 與清理
internal/doctor/                 M1 環境檢查
tests/helpers/                   PID／hostname／marker／FD 測試工具
tests/integration/               特權驗收與故障注入
docs/adr/0001-bootstrap-and-exec.md
docs/milestones/m1-evidence.md
Makefile
README.md
```

模組可依實作調整；不要求為這份目錄建立空檔或空 abstraction。Runtime 依賴限 Go stdlib 與確有需要的 `golang.org/x/sys/unix`。

測試入口：`make build`、`make test`、`make integration`、`make smoke`。`make test` 不要求 root；integration／smoke 明確要求 Linux root，缺少條件必須報錯而非靜默跳過。Smoke 至少涵蓋 namespace、hostname、barrier、正常退出與 setup-error。

Evidence 記錄 WSL／VM 類型、distribution、架構、kernel、Go 版本、測試時間、執行命令、實際輸出及每項 pass/fail/pending；不保存 SSH 私鑰或連線秘密。

## 11. 完成定義

- WSL2 通過 build、gofmt、go vet、無特權測試與 M1 全部整合案例。
- 已交付最小可執行版本、可重現腳本、正／負案例、ADR 與真實測試輸出。
- 原理筆記能解釋：kernel 提供哪些機制、程式負責哪些協定、哪些失敗案例能推翻目前假設。
- README 清楚標示本階段仍共用 host filesystem／network，以及 PID 1 與安全策略的限制。
- 使用者提供 VM 後，透過 SSH 在 VM build 並重跑相同矩陣；全數通過才將 M1 標為完成。

實測環境、來源 manifest、輸出與階段限制以 [M1 evidence](docs/milestones/m1-evidence.md) 為準。實作採用短暫 ptrace exec tracking 作為成功證據；host 不允許時在 START 前失敗，設計取捨見 [ADR 0001](docs/adr/0001-bootstrap-and-exec.md)。
