# M4 — 跨命令生命週期與 state

本階段交付可獨立管理的具名容器。驗收環境為 Linux amd64、rootful、可信 rootfs 與 workload。完整實測見 [M4 evidence](docs/milestones/m4-evidence.md)。

## 使用契約

| 命令 | 成功時的行為 |
| --- | --- |
| `create ID --config FILE` | 保存有效設定，建立獨立 monitor、namespace init、掛載及 control socket，等到 READY 才返回。payload 尚未建立 |
| `start ID` | 只接受 created。解除 barrier，取得 exec 證據並記錄 running 後返回。允許指令在返回前已經退出 |
| `state ID` | 輸出單一 JSON 物件。活躍狀態須與 monitor 核對 |
| `ps` | 輸出依 ID 排序的 JSON 陣列，含已停止及 unknown 的記錄 |
| `logs ID` | 讀取當下已保存的 stdout 與 stderr，各送至對應 stream。可重複讀取，沒有 follow 或跨 stream 全序 |
| `wait ID` | 等待退出紀錄，CLI 的退出碼就是 payload 的退出碼。已退出可重複查詢。缺失時顯示 unknown 並回 125 |
| `kill ID [SIGNAL]` | 只接受 running。可用 `--signal NAME`、名稱、SIG 前綴或 1–64 的編號。預設 TERM。單次轉送，無停止倒數。KILL 直接結束 namespace |
| `stop ID [--timeout 3s]` | 轉送 TERM 並等候。逾時後殺 PID 1，等待結束及 log 清理。已停止回 0，created 或 unknown 回 125 |
| `delete ID [--force]` | 可刪除 created、stopped 和已確認失去 owner 的 unknown。running 預設拒絕，force 先終止並等待。刪除後同名可重建，重複刪除回 125 |
| `run ID [--rm] --rootfs PATH -- COMMAND ...` | 具名 create、start、前景輸入輸出、wait。CLI 正常收尾時依 --rm 刪除，預設保留狀態與 logs。未指定 ID 則使用 M3 前景模式 |

輸入錯誤回 2，操作、協定與環境失敗回 125。找不到指令回 127，其他無法執行的指令回 126。這兩種 exec 失敗時 start 與 wait 都會回報該碼。若成功執行後程式自行退出 127，start 回 0，wait 回 127，startedAt 有值。被訊號終止時保存 signal 並回 128 加編號。

## 設定與儲存

- ID 接受 1–63 個 ASCII 英數字、底線、連字號或點，首字必須是英數字，禁止連續兩個點。一次執行使用獨立 generation。
- [設定範例](examples/busybox.json) 使用 schemaVersion 1。rootfs 必填，相對路徑從設定檔目錄解析並保存絕對路徑。process.args 的第一項必須是容器內絕對路徑，不透過 host shell。
- 預設 hostname 是 gocontainer，network.mode 僅支援 none。process.cwd 預設 /，process.env 省略時為 PATH=/usr/bin:/bin，明確傳入空陣列即使用空環境。拒絕未知欄位、重複環境鍵與尚未支援的 resources、security、uid、gid。
- setupTimeoutNs 預設 5 秒，最大 1 分鐘。建立與 exec 各計一次，created 等待期間不倒數。stopTimeoutNs 預設 3 秒，最大 24 小時。CLI stop 的 timeout 可覆蓋。logLimit 以 bytes 計，每個 stream 預設 1 MiB，最大 64 MiB。設定檔及內部啟動訊息各有 64 KiB 上限。
- create/start 使用 /dev/null 作為 stdin。具名 run 透過 pipe 接入 stdin，前景轉送沿用 M3 的非阻塞策略。具名容器由 monitor 管理兩份 logs，不接受 --log-dir。超過上限只另加一次截斷記號，仍繼續讀取。
- /run/gocontainer/ID/ 內放 state.json、config.json、control.sock，目錄本身作為 flock 對象。/var/lib/gocontainer/ID/ 保留 state.json、stdout.log、stderr.log。delete 只處理已知項目，保留使用者 rootfs。遇到未知檔案會記錄 cleanupPending，移除阻礙後可重試。
- state 記錄 schemaVersion、id、generation、status、bootId、init 及 monitor 的 host PID 與 startTime、時間戳、exitCode、signal、oomKilled、lastError、cleanupPending、ownedResources 與停止期限。沒有證據時 exitCode 或 signal 為 null。oomKilled 在 M5 之前為 null。

## 驗收邊界

正常流程是 creating → created → running → stopped → 刪除。拒絕重啟 stopped。並行 create 與 start 都只能有一個成功。驗收必須證明建立後沒有 marker、啟動後出現、原始設定改動無效、CLI 離開後程序仍活著、log 可讀、身分不符拒絕 kill，並涵蓋重複操作、逾時及 monitor 被殺。

M4 透過 PID namespace 收斂程序樹。M5 才加入 workload cgroup 與 OOM 證據，M6 處理權限限制。沒有 PTY、restart 或全域 daemon。異常失去前景 CLI 時，獨立 monitor 繼續監督，必要時以 delete 清除保留記錄。
