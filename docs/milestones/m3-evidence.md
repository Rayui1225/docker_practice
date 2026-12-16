# M3 驗收紀錄

狀態：完成。2026-12-02（Asia/Taipei），相同程式來源在 WSL2 與 Linux VM 通過 M0–M3 完整 smoke，沒有 skip。

基準 commit：M2 `8219f20`。本次驗收來源由各 report 的 `sourceFiles` SHA-256 manifest 識別；已核對兩環境 M0、M1、M2、M3 每份 manifest 的 36 個檔案，均與這次 Windows 工作區的程式來源一致。文件未列入程式 hash。

## 環境與命令

| 項目 | WSL2 | VM |
| --- | --- | --- |
| Distribution | Ubuntu 24.04.1 LTS | Ubuntu 24.04.2 LTS |
| Kernel | 6.18.33.2-microsoft-standard-WSL2 | 6.17.0-20-generic |
| 架構／Go | amd64／1.27.3 | 同左 |
| BusyBox | 固定 SHA-256 的 static amd64 1.35.0 | 同左 |
| 工作副本 | /root/gocontainer-m0 | /home/rayui/gocontainer-m0 |
| Build/check | WSL 預設 root | rayui，一般使用者 |
| 最終 smoke（Asia/Taipei） | 22:38:18–22:38:26 | 22:38:45–22:39:27 |
| M3 report ID | m3-20261202T143825.221852Z | m3-20261202T143923.000735Z |

```sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
# 單獨驗收 M3：
make integration-m3
```

兩環境均通過 build、gofmt、go vet、Go unit tests、五項 Python 素材測試、M0 九組回歸、M1／M2 各十五組 CLI／matrix 包裝案例，以及 M3 二十組 CLI／matrix 包裝案例。M3 matrix 實際執行九個 Go TestM3 群組，另有 TERM／INT／QUIT、normal／unread／broken sink、四種 setup／exec failure 子案例。

## 原始輸出

- WSL：[smoke](evidence/m3/wsl/smoke.log)、[M3 report](evidence/m3/wsl/report.json)、[bootstrap tests](evidence/m3/wsl/bootstrap-tests.log)、[M0](evidence/m3/wsl/m0-report.json)、[M1](evidence/m3/wsl/m1-report.json)、[M2](evidence/m3/wsl/m2-report.json)、[mountinfo](evidence/m3/wsl/mountinfo.txt)。
- VM：[smoke](evidence/m3/vm/smoke.log)、[M3 report](evidence/m3/vm/report.json)、[bootstrap tests](evidence/m3/vm/bootstrap-tests.log)、[M0](evidence/m3/vm/m0-report.json)、[M1](evidence/m3/vm/m1-report.json)、[M2](evidence/m3/vm/m2-report.json)、[mountinfo](evidence/m3/vm/mountinfo.txt)。
- Windows：[native unit tests](evidence/m3/windows/tests.log)、[unsupported platform／125](evidence/m3/windows/run.txt)。以固定 WSL Go 交叉編譯後回 Windows 執行。

另外通過 linux/arm64 cross-build；未宣稱 arm64 實機驗收。歷史 M1／M2 evidence 不改寫，本次 report 的公開 CLI 使用 M3 supervisor。

## M3 spec 對照

| ID | 結果 | 實測 |
| --- | --- | --- |
| M3-01 | Pass | PID > 1、PPID=1、PGID=PID；exit 7 與 ExecConfirmed 正確 |
| M3-02 | Pass | 缺檔 127、不可執行 126，均未確認 exec；exec 前 exit 0 為 runtime 125 |
| M3-03 | Pass | HUP 先傳至 main 與 worker 並繼續，再驗證 TERM／INT／QUIT；公開 CLI 另實收 HUP→TERM／INT，handler 回 23／24 |
| M3-04 | Pass | Worker parent 退出；grandchild 觀察 PPID=1 後退出，main 確認其 proc entry 消失才退出 |
| M3-05 | Pass | Main 與 setsid worker 忽略 TERM，250 ms stop deadline 後回 137／signal 9；host tree 三個 PID 全部消失，rootfs 可重用 |
| M3-06 | Pass | Main exit 7，忽略 TERM 的 setsid worker 被清除，main code 保留 |
| M3-07 | Pass | 每個 stream 各 32 MiB，在 normal／unread／broken foreground sink 下都完成，log 精確為 1 MiB prefix 加 marker；caller flags 不變 |
| M3-08 | Pass | Setup error、READY stall、exec stall、exec 前 exit 0 均有界失敗；刪除 log-dir、預放 log symlink、既有 log-dir 均拒絕或回 125，protected file 未變 |
| M3-09 | Pass | READY 時無 payload marker；non-CLOEXEC FD 200 確認曾繼承但 payload 不可用；300 ms workload 超過 150 ms setup deadline 仍正常；context cancellation 正確轉 TERM |
| M3-10 | Pass | Monitor SIGKILL 後 init／main／setsid worker 全部消失；十輪 main exit 後無 waitable child，host mountinfo 回基線 |
| M3-11 | Pass | Supervisor 路徑 proc 只見 PID 1 與 helper；五個 namespace 不同，root／proc／dev／tmp 四個 mounts、devices／tmpfs／loopback 與 host path 邊界通過 |
| M3-12 | Pass | 兩環境完整 smoke 與公開 CLI signal 案例通過 |

## 觀察與限制

新 proc view 同時包含 init 與 payload，例如 WSL `[1,9]`。不能假設 payload 一定是 PID 2：Go runtime 的 threads 也會消耗 namespace PID。M1／M2 的歷史直接 exec 機制移入 integration-only test source，仍以原本 PID 1 payload 假設驗證；production 一律要求 supervisor。

Init 的 payload exec 證據由 Go exec-error pipe 與 kernel exec SIGTRAP 組合取得，唯一 wait owner 在 init startup thread；host 只 wait init。TERM／INT／QUIT 的 grace timeout 不重設，HUP 不觸發 timeout。Kernel 提供 PID namespace init death 的整棵 tree 收斂，程式負責 group forwarding、deadline、exit 記錄與 single reaper。

Log prefix 有大小上限；超限、reader 過慢／中斷與磁碟記錄錯誤分別處理。Foreground 轉送可能丟資料，指定 log-dir 才保留完整 bounded prefix，並在 pipe EOF 後落盤；monitor SIGKILL 不保證保存尚在記憶體中的輸出。

本階段仍只執行可信 rootfs／payload，尚未套用 workload cgroup 或 M6 權限／seccomp。Monitor 仍與 foreground CLI 同一 process；M4 才交付跨命令 lifecycle 與獨立 lifetime。詳見 [M3 spec](../../milestone_three_spec.md) 與 [ADR 0003](../adr/0003-init-signals-and-output.md)。
