# ADR 0004 — 每個具名容器有一個獨立 monitor

2026-12-16

## 決定

M3 的 monitor 由前景 CLI 執行。M4 中，create 透過同一支 binary 的 _monitor 入口建立新 session，傳入設定與啟動回覆管線。monitor 再走 M3 的 _bootstrap 路徑。只有 monitor 持有 init 的 process handle、wait、control pipe 和 log 檔。CLI 不會對 state 檔內的 PID 直接呼叫 kill 或 waitpid。

```text
create CLI ── launch / created ── monitor ── CONFIG / READY ── PID 1
                                      │                         │
start CLI ─── control.sock ────────────┤──── START ──────────────┤
                                      │                         └─ payload
state / kill / stop CLI ──────────────┤◀─── RUNNING / EXIT ──────┘
                                      └─ state.json、stdout.log、stderr.log
```

## 分工與競爭

- lifecycle 的事件迴圈序列化請求、發布狀態及處理啟動回覆。bootstrap 的事件迴圈負責 init 的管線、wait 與停止期限。兩者在同一個 monitor process，用 channel 傳遞事件。PID 1 繼續以單一 wait4 owner 回收所有 children。
- create 先以 mkdir 保留 ID，再鎖目錄。monitor 持有 flock 到 logs 同步、退出紀錄發布完成。其他命令透過 socket 要求 monitor 操作。復原和刪除需取得同一把鎖，再核對 generation 與目錄 inode。保留原本的 rootfs 獨佔鎖，防止不同 ID 共用可寫來源。
- READY 暫停 setup timer。monitor 寫入 created 才通知 create。第一個 start 占用 pending 回覆，後續 start 無法再次釋放 barrier。收到 PID 1 的 RUNNING 後才寫 running 並回覆，exec 失敗則先保存 stopped 與原因。正常執行期間沒有 setup 倒數。
- CLI 檢查 boot ID、/proc 的 PID 啟動時間及 Unix socket 的 SO_PEERCRED。monitor 再比對記憶體中的 generation、init 與 monitor 身分，拒絕過期命令。一般訊號由 init 轉送到 workload process group，強制停止透過 monitor 原有的 os.Process handle 結束 PID 1。
- wait 每 50 ms 讀取原子替換的快照，不占用控制連線或長期持有鎖。每次都核對容器身分，避免等待途中誤讀同名新容器。代價是輪詢及最多約一個輪詢週期的觀察延遲。

## 落盤與故障

每個 JSON 檔都在同一目錄寫暫存檔、同步檔案、rename、同步目錄。先發布持久副本，再更新 /run。兩個檔案各自原子更新，跨檔案系統沒有共同交易。stdout 和 stderr 分別追加到獨立檔案，退出時先同步 logs，再發布最終狀態。monitor 突然死亡時，尚未同步的資料可能遺失。

快速退出時 init 和 socket 可能先消失，monitor 還在同步 logs。CLI 在這個時間窗重新讀取狀態並有界等候鎖。若 owner 確實消失，優先採用身分相同的持久退出紀錄。沒有可信結果就標為 unknown，拒絕虛構成功。若 init 意外消失但 monitor 仍能完成清理，則記錄 stopped、lastError 及空的 exitCode。

delete 依固定路徑清理，遇到未知項目會停止並保留診斷。未使用遞迴刪除，也不依設定中的 rootfs 或可編輯的 ownedResources 選擇刪除目標。完整的逐階段故障注入和任意中斷點復原由 M7 驗收。
