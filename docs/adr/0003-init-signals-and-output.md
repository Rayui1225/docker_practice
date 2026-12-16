# ADR 0003 — PID 1 supervisor 與有界輸出

日期：2026-12-02（Asia/Taipei）

## 問題與決定

M2 將 PID 1 直接 exec 成 payload，因而要求每個 payload 自行處理 init 的特殊 signal／孤兒回收責任。M3 保留 Go re-exec child 為 init，再以標準庫建立獨立 process group 的 payload。Host parent 演進為 foreground monitor；M4 才將 monitor 與 CLI 的 lifetime 拆開。

Init 的 startup thread 透過 LockOSThread 固定。建立 payload 時 Go 的 StartProcess／forkExec 先透過 CLOEXEC error pipe 回傳 errno，再由 init 的唯一 wait owner 取得 PTRACE_TRACEME exec SIGTRAP 並 detach，才傳 RUNNING。這保留 M1「不能只相信 EOF」的證據要求，同時將 exec tracing 的 owner 從 host 移到 payload 的真正 parent。沒有在 Go raw fork 後執行任意 runtime 程式。

Host 唯一的 Process.Wait goroutine 只 wait init。Init startup thread 以 wait4(-1, WNOHANG) 回收 payload 與 adopted children，不使用 Cmd.Wait；SIGCHLD 喚醒後 drain 到無事件。週期 sweep 防止 coalesced／溢位通知造成長期 zombie。

Control pipe 在 child NewFile 前設 O_NONBLOCK，讓 Go poller 管理讀取。退出時先 Close 解除 control reader 的等待，再 join goroutine；只關 closed channel 無法中斷一個阻塞中的 inherited FD read，初次測試已觀察到這個退出等待並修正。

## Signal 與 tree lifetime

Host 收到 TERM／INT／HUP／QUIT 後傳 signal message，init 用 kill(-pgid, signal) 轉送。TERM／INT／QUIT 啟動固定停止期限；HUP 不啟動停止期限。需要捕捉原始 signal，所以 CLI 不再將 TERM 與 INT 都折成一個取消 context。

Main payload 的終止定義本次 run 的 lifetime。Init 記住其 wait status，再 kill(-1, SIGKILL) 終止同 namespace 剩餘程序，回收到 ECHILD 才發 EXIT。Main 活著時的 orphan 會正常被回收，而非等待 main 結束才處理。

Stop timeout 時 host 殺 namespace PID 1；kernel 會終止其 namespace 的全部程序，所以 setsid／setpgid 逃離原 group 也無法存活。這只適用目前每次 run 專用的 PID namespace。M5 的 cgroup kill、統計與 OOM 證據尚未提供。Monitor SIGKILL 的收斂沿用 Pdeathsig，建立 init 的 host OS thread 必須持續存活。

## Logs 與前景輸出

每個 stream 都有獨立 drain owner，記憶體只保存有界 prefix，超過上限後繼續讀取並丟棄。指定 log-dir 時在 EOF 後以 O_EXCL 寫入 prefix 與截斷記號。Log 寫入錯誤不會讓 workload pipe 停止 drain，錯誤最後回報為 runtime failure，附原 payload exit。

若直接在 drain owner 對外部 stdout pipe 做阻塞 write，無人讀取會讓 workload 卡住。有界 queue 只能延後問題，仍需處理永遠卡在 write 的 goroutine。因此對 pipe／terminal 經 proc FD 重新 open，取得獨立的 O_NONBLOCK file description，再用非阻塞 syscall.Write 轉送；不修改 caller 原本的 O_NONBLOCK flag。遇到 EAGAIN／reader 中斷時，停止該 stream 的前景轉送，但持續保存有界 prefix。Result 區分 truncation 與 foreground dropped。一般檔案直接寫入；不承諾任意失效 filesystem 的硬即時期限。

這是明確取捨：前景轉送採 best effort，指定的 bounded log file 才是 prefix 的完整記錄。M3 尚未提供 log query 命令、crash-durable flush 或 CLI-independent monitor。每個檔案最多 limit 加固定 marker，兩個 stream 不保證精確全序。

## 回歸與後續

M1／M2 直接 exec 的舊 parent 移至 direct_integration_linux_test.go；production 不包含這個實作，production child 也拒絕未要求 supervisor 的 CONFIG。舊機制測試保留原本的 PID 1 payload 假設，新 TestM3 另驗證 PID > 1 的真實公開行為與 rootfs 邊界。測試 hooks 只在 integration binary 安裝；production 不讀 host 測試環境。

Ptrace 對 setuid／file capabilities 的 exec 語意限制仍存在；M6 需延續 M1 的不追蹤安全 spike，另外驗證最終 credentials／NNP／seccomp，不能拿目前 traced exec 當證據。

## 依據

- [Linux PID namespaces](https://man7.org/linux/man-pages/man7/pid_namespaces.7.html)：PID 1 的 adoption、signals 與退出後 namespace 收斂。
- [waitpid](https://man7.org/linux/man-pages/man2/waitpid.2.html)：wait4／WNOHANG、zombie 與 ECHILD。
- [Go forkExec 原始碼](https://go.dev/src/syscall/exec_unix.go)：標準庫 fork/exec 與 errno pipe。
