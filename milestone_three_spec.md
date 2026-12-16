# M3 — Init、signals 與退出語意

狀態：實作完成，驗收紀錄見 [M3 evidence](docs/milestones/m3-evidence.md)。

## 目標與程序分工

M2 的 namespace child 會直接 exec 成為 payload。M3 將它保留為 PID 1 supervisor，payload 另行建立，具獨立 process group。任意可信 BusyBox／Go 程式都不必自行實作 PID 1 的孤兒回收責任。

```text
foreground CLI / host monitor
  └─ namespace init (PID 1)
       └─ main payload (PID > 1, PGID = PID)
            └─ workload descendants
```

Host monitor 仍與 CLI 同一 process；跨 invocation 的獨立 monitor、state、control socket 與 create/start/stop/logs 命令留在 M4。M3 stdin 仍為 `/dev/null`，沒有 PTY。

## CLI 契約

```sh
sudo ./bin/gocontainer run --rootfs ./testdata/rootfs \
  --setup-timeout 5s --stop-timeout 3s \
  --log-dir /tmp/demo-logs --log-limit 1048576 \
  -- /bin/sh -c 'echo hello; exit 7'
```

- rootfs、hostname、argv、env、cwd 與 M2 相同。
- `--stop-timeout` 必須大於零，預設 3 秒；不限制正常 workload 執行時間。
- `--log-limit` 每個 stream 的 prefix 上限，預設 1 MiB，範圍 1–64 MiB。
- `--log-dir` 可省略。指定時必須是尚不存在的目錄，runtime 建立 mode 0700；結束時各保存 mode 0600 的 `stdout.log`／`stderr.log`，不覆寫既有檔案。
- 未指定 log-dir 時只保留本次執行的有界記憶體 prefix 並轉送 foreground，退出後不提供查詢。指定 log-dir 才有可保留的檔案。
- stdout／stderr 各最多轉送 prefix 加截斷記號；互不保證全域順序。前景 pipe／terminal 使用非阻塞輸出，讀者過慢或中斷時停止轉送該 stream，但繼續 drain workload pipe 並完成有界 log。需要完整 prefix 時以 log-dir 檔案為準。
- 超過上限時附加固定記號 `\n[gocontainer: output truncated]\n`；每個 log 最多 limit 加記號長度。超過上限的資料持續 drain 並丟棄，記憶體與檔案不隨輸出量成長。
- Logs 在 workload／init 結束、pipe EOF 後寫入。M3 不承諾 monitor SIGKILL 後保留記憶體中尚未落盤的 logs；M4 的持久化策略另行定義。
- Log 儲存失敗仍 drain pipes、完成 process cleanup，最後回 125 並保留原 payload exit 的錯誤資訊。前景 reader 中斷本身不改變 workload exit。

## 啟動與 exec 證據

1. Host monitor 鎖 rootfs，建立 control／status 與兩條 output pipes，再建立五種 namespace 的 PID 1。
2. Init 完成 M2 掛載邊界，回 `READY` 並等待 `START`；此時 payload 不存在。
3. Init 註冊 signals，以 `os.StartProcess` 建立 payload，設定 `Setpgid` 與 `Ptrace`。
4. Go 標準庫的 exec-error pipe 回報 errno。Init 也必須由唯一 wait owner 取得初次 exec 的 kernel SIGTRAP stop，再 detach；只收到 EOF 或 init 提早退出不能視為成功。
5. Init 回 `RUNNING`；host monitor 才設定 ExecConfirmed 並解除 setup deadline。
6. 正常退出時 init 回 `EXIT`，包含 main payload 的 exit code／signal；host 同時驗證 init wait status 與 EXIT 記錄一致。

此處沒有 raw fork 後繼續執行 Go。Init 鎖定 startup OS thread，讓 ptrace 操作與 wait 保持同一 owner。追蹤只用於 exec 證據；setuid/file capabilities 的限制沿用 M1，不把這些 exec 當作 M6 權限驗收。

## Signals、reaping 與停止

- CLI 接收 SIGTERM、SIGINT、SIGHUP、SIGQUIT，以 versioned control message 通知 init。
- Init 對 `-payloadPID` 送同一個 signal，涵蓋整個原始 workload process group。
- SIGTERM／SIGINT／SIGQUIT 第一次送出後啟動 stop timeout；後續 signal 不重設期限。SIGHUP 只轉送，不啟動停止期限。
- context cancellation 在執行中等同請求 SIGTERM。尚未完成啟動時取消視為 setup 失敗，回 125。
- 逾時後 host SIGKILL namespace PID 1，由 kernel 終止 namespace 全部 tasks，包含另開 session／process group 的 descendants。M5 才改為 cgroup 層級操作與統計。
- PID 1 用單一 `wait4(-1, WNOHANG)` owner drain 所有可回收 children；SIGCHLD 可合併，因此每次都回收到無可用狀態，並用週期 sweep 補足通知溢位。
- Main payload 活著時，已退出的 adopted orphan 也會被回收。Main 結束後，init 對 namespace 其他程序送 SIGKILL，再回收到 ECHILD，才發 EXIT。
- Host 只 wait init；不與 init 爭搶 payload wait。Init 不呼叫 payload 的 Process.Wait／Cmd.Wait。
- Host monitor SIGKILL 時 Pdeathsig 終止 init，kernel 收斂其 namespace；rootfs lock 在 owner 消失後釋放。

## 退出碼

| 情況 | 回傳 |
| --- | --- |
| Main 正常退出 | 原 exit code，例如 7 |
| Main 被 signal 終止 | 128 + signal，另保留 signal 欄位 |
| 已執行 workload 的停止逾時 | 137／SIGKILL |
| 指令不存在／無法執行 | 127／126，ExecConfirmed=false |
| Setup、協定、init 異常、log 儲存失敗 | 125 |
| CLI 參數錯誤 | 2 |

不能用 init 的 0 exit 或 status pipe EOF 虛構 main 成功；必須有合法 RUNNING、EXIT 與對應的 init wait 結果。

## 驗收

| ID | 必須成立的案例 |
| --- | --- |
| M3-01 | Payload PID > 1、PPID=1、PGID=PID；exit 7 原樣返回 |
| M3-02 | 缺檔 127、不可執行 126；缺 exec 證據不能回成功 |
| M3-03 | TERM／INT／QUIT 傳至 main 與 group worker；HUP 不提早結束 |
| M3-04 | Orphan 被 PID 1 接管並在 main 仍存活時回收，不留 zombie |
| M3-05 | 忽略 TERM 並另開 session 的 worker，在 stop timeout 後與整棵 tree 消失 |
| M3-06 | Main 自行退出時，另開 session 的剩餘 worker 也消失 |
| M3-07 | 兩個 stream 各輸出 32 MiB；無人讀 stdout 時仍有界完成；logs 上限及記號正確 |
| M3-08 | Log 儲存失敗、已存在 log-dir、setup／exec stall、exec 前 exit 0 有明確失敗 |
| M3-09 | START barrier、洩漏 FD 200、setup deadline 與 context cancel 契約正確 |
| M3-10 | Monitor SIGKILL 後 tree 消失、rootfs 可重用；十輪執行不留 waitable child 或 host mount |
| M3-11 | Supervisor 路徑仍維持 M2 rootfs、五種 namespace、最小裝置與 loopback 邊界 |
| M3-12 | WSL 與 VM 的 M0–M3 smoke 全數通過；公開 CLI 實際收到 TERM／INT 可正確轉送 |

所有測試使用 bounded helpers 與 host watchdog。舊 M1／M2 的直接 exec 模式移至 integration-only test source，僅作機制回歸；公開 CLI 一律使用 supervisor。
