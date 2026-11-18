# ADR 0000：M0 環境探測與失敗邊界

狀態：已採用。M0 只建立可驗證的開發基線。

## 執行流程與不變條件

CLI 驗證 scope／參數後建立整體 deadline；Linux 平台檢查 euid、proc 與 kernel。Namespace 探測使用 `os/exec` re-exec `/proc/self/exe`，在 `SysProcAttr.Cloneflags` 指定 PID、UTS、mount、IPC namespaces。Child 從專用 FD 3 讀取有上限的內部設定，在其 mount namespace 設 recursive private propagation、改 hostname、確認自己為 PID 1，送 ready 後等待 parent 關閉通道。Parent 在 child 活著時比較 namespace identities，最後唯一地 wait child。

Cgroup 探測先確認非 root 專用 parent、filesystem magic、unified membership 與 controllers，再原子取得隨機 leaf。寫入／讀回有界限制後啟動等待設定的 helper，將它移入 leaf 並確認 membership，才送出允許退出的訊息。唯一 wait owner 回收 helper 後以非遞迴 Remove 刪 leaf，清理失敗保留確切路徑與錯誤。

Host namespace 與 mount propagation 不被修改；probe 不執行使用者任意指令；所有傳遞設定使用 argv／FD，不拼接使用者 shell 字串。Rootfs 建置也不掛載任何 filesystem。

## Kernel 提供什麼，程式負責什麼

Kernel 提供 namespace clone、mount propagation、cgroup controller 檔案、process identity 與 wait。程式負責選定委派邊界、驗證輸入、probe 生命週期、期限、讀回確認、ownership、回報與清理。

`SysProcAttr` 使用 Go 支援的 child 建立流程；沒有在 raw fork 後執行 Go，也沒有在 parent 臨時 setns。Private propagation 在新 child namespace 內設定。這是 M0 短命探測，不提前實作 M1 公開 bootstrap 協定或 M3 init supervisor。

## 失敗與期限

整體預設 30 秒、單項預設 5 秒；command context 殺死逾時 child，parent 必須 wait。SIGINT／SIGTERM 取消 context 並嘗試正常清理；child 設定 parent-death SIGKILL 作額外防護。Unit tests 以真實 re-exec helper 驗證等待 FD 時被取消／逾時後已 wait 回收。Integration 外層再有 180 秒 watchdog。

SIGKILL、host crash 或斷電無法保證 parent 執行 defer；可能留下空的 probe cgroup。Doctor 不宣稱具備 crash recovery；此類殘留須先確認無程序後由操作人員檢視清理，或在停止專案專用 service 時收斂。跨 invocation 恢復屬後續 state／cleanup milestones。Parent-death 的 Go thread 相關限制亦不作為 M1 已完成的證據。

## 能推翻假設的測試

- 非 root 與移除 CAP_SYS_ADMIN 的實機案例，驗證身分與能力不混為一談。
- 真正 cgroup child 未啟用 subtree controllers，驗證 doctor 不默默修正缺項。
- 私有 mount namespace 內將 parent bind 為唯讀，驗證實際寫入失敗；host mounts 前後一致。
- 極短 deadline 與阻塞 helper cancellation，驗證失敗有界、child 已回收。
- 連續十次實際 probe，比較 parent children 與 `/proc`，驗證成功／失敗未持續累積資源。
- 損壞 checksum、非 ELF 與 symlink escape fixture，驗證 rootfs 失敗不發布半成品。

## 依賴選擇

Go runtime 僅使用 stdlib；沒有外部 module。Python 3.12 stdlib 負責固定下載、ELF／manifest 驗證與驗收報告；systemd、sudo、util-linux 與 make 是環境工具。後續 milestone 若需 x/sys，再記錄新增依賴的理由。

參考：[cgroup v2 官方文件](https://docs.kernel.org/admin-guide/cgroup-v2.html)、[Go SysProcAttr](https://pkg.go.dev/syscall#SysProcAttr)。
