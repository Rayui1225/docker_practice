# M4 驗收紀錄

2026-12-16，WSL2 與專用 Linux amd64 VM 均通過 `make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab`。基準為 M3 commit 307ac8c。兩份 M4 report 的 sourceFiles 各含 45 個 SHA-256，涵蓋程式碼、腳本、測試、建置設定與範例。

| 環境 | Kernel | 實測紀錄 |
| --- | --- | --- |
| WSL2 | 6.18.33.2-microsoft-standard-WSL2 | [完整 smoke](evidence/m4/wsl/smoke.log) · [M4 report](evidence/m4/wsl/report.json) · [Go race](evidence/m4/wsl/race.log) |
| VM | 7.0.0-38-generic | [完整 smoke](evidence/m4/vm/smoke.log) · [M4 report](evidence/m4/vm/report.json) |

兩邊各通過 build、gofmt、go vet、Go 單元測試、五項 Python 素材測試，以及 69 組整合案例（M0 9、M1 15、M2 15、M3 20、M4 10，含舊版的 matrix 包裝案例）。VM 使用 rayui 建置和執行一般測試，特權整合透過 sudo。另在 WSL 對 lifecycle、bootstrap 單元測試執行 race detector，通過 linux/arm64 和 windows/amd64 交叉編譯。ARM64 未做實機驗收。

## M4 的十組實測

| 項目 | 兩環境結果 |
| --- | --- |
| create 與 start | created 時 init 已存在、marker 尚未出現。修改原設定後 start 仍用原 env、cwd 和 argv。可即時讀取兩個 stream，wait 返回 7 |
| 競爭與重用 | 六個並行 create 只有一個成功，六個並行 start 同樣只有一個成功。created 等待超過設定期限仍可啟動。其他 ID 共用 rootfs 會失敗 |
| 身分與訊號 | 修改 init 或 monitor 啟動時間、boot ID、generation 都無法送出 KILL。復原後 USR1 handler 建立 marker，TERM handler 正常退出 23 |
| 停止逾時 | 忽略 TERM 時等 200 ms，再強制結束，init 消失，wait 回 137，signal 為 9 |
| exec 與快速退出 | 缺檔 127、不可執行 126、成功 exec 後自行退出 127。start 的結果及 startedAt 能區分三種情況 |
| monitor 遺失 | SIGKILL 後 init 消失、state 為 unknown、wait 回 125，清除後可用同一 rootfs 重建 |
| init 遺失 | init 被外部終止後保留錯誤，無 EXIT 證據時 exitCode 為 null |
| 前景 CLI 離開 | 終止具名 run 的 CLI 後仍可從另一個程序查詢 running、送 KILL 與 wait |
| stdin、logs 與 --rm | cat 收到輸入，logs 可重讀，輸出截斷正確。正常退出、setup 和 exec 失敗皆驗證 --rm |
| 設定與刪除 | 非法 ID、尚未支援的 resources 被拒。未知檔案會保留並記錄 cleanupPending，排除後可重試 |

同時驗證 running 預設禁止刪除、force 可清除、stopped 禁止再 start、重複 stop 成功、重複 delete 回 125。停止後移除測試容器的 /run 副本，仍可取得持久退出碼和 logs。這項測試模擬揮發性資料消失，未實際重啟主機。

重跑單一階段用 `make integration-m4`。詳細介面與取捨見 [M4 規格](../../milestone_four_spec.md) 和 [ADR 0004](../adr/0004-lifecycle.md)。
