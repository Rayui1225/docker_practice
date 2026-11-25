# ADR 0001：M1 bootstrap 與 exec 成功證據

日期：2026-11-18（Asia/Taipei）。狀態：已採用，WSL／VM 驗收通過，見 [M1 evidence](../milestones/m1-evidence.md)。

## 啟動順序與不變條件

Parent 驗證 argv、hostname、平台與權限，在固定 OS thread 上建立 child。Child 以 Go 支援的 process creation 加 PID／UTS／mount／IPC namespaces，re-exec 本 binary；child 的 package init 將 bootstrap main 鎖在啟動 thread，確保最後 exec 的是已追蹤的 thread-group leader。

FD 3 是 parent → child 控制管道，FD 4 是 child → parent 狀態管道。設定與訊息都採 versioned、大小有界的 newline JSON。Child 設 private propagation、hostname，送 READY，等待 START。Parent 在 READY 後才啟用 PTRACE_SEIZE／PTRACE_O_TRACEEXEC，再發 START。Child 送 EXECING、關閉控制 FD，將狀態 FD 設 CLOEXEC，呼叫 syscall.Exec。

成功必須同時有合法 READY／EXECING 順序、狀態通道 EOF 與 kernel PTRACE_EVENT_EXEC；缺少 kernel event 的死亡一律不是成功啟動，即使 exit code 是 0。Exec 失敗則狀態管道傳回 ERROR（127／126）。Parent 在 exec event 停點 detach，才讓 payload 執行；setup timeout 到此解除，之後等待 payload 正常結束不受 setup timeout 限制。

Parent 只有一個 wait owner：固定 thread 上的 wait4 loop，同時處理 tracing 停點與最終退出；不用第二個 Cmd.Wait／waitpid goroutine。管道讀取 goroutine 只讀協定，deadline／取消監督 goroutine 只發 kill，兩者結束時都 join。處理 bootstrap 期間的 signal-delivery stop，避免 Go runtime signal 造成啟動卡死。

## 為何加入 exec event

Close-on-exec pipe 的 EOF 也可能來自 child 被 SIGKILL、崩潰或意外 exit。單靠「即將 exec」加 EOF 仍不能區分這些情況。M1 使用 Linux exec tracing，得到 payload 首個 userspace 指令前的明確 kernel 事件；若 ptrace 被主機政策拒絕，在 START 前失敗，不靜默降級。

這增加一項 M1 host 前提：root parent 必須能 trace 自己的 bootstrap child。啟動時實際檢查；doctor bootstrap 仍提供 M0 namespace 能力檢查。Tracing 只持續到 exec event，不追蹤 payload 日常執行。被 trace 的 exec 有 setuid/file capabilities 語意限制，因此 M1 不承諾提升權限的 binary 行為；完整 credentials/security 設計屬 M6。NNP/capability spike 另用不受 trace 的專用測試 helper 執行，避免混淆。

## Parent death 與 Go threads

Parent 的建立／trace／wait owner 在同一個鎖定 thread 上，維持到 child 回收，避免 Pdeathsig 綁定的建立 thread 提早退出。使用 SysProcAttr.Pdeathsig=SIGKILL，並以控制管道的 EOF 作另一條 setup 拒絕路徑。已對照 Go 1.27.3 syscall/exec_linux.go 的 PR_SET_PDEATHSIG 與 parent identity 檢查；跨 PID namespace 的親子可見性不能只靠 getppid 數值推論，因此仍必須有控制 pipe EOF、status pipe 寫入失敗與 START barrier。實機在 READY 前與 START barrier 殺 parent，驗證 child 消失且 marker 未建立，不以 defer 作保證。

LockOSThread 只固定執行 syscall 的 goroutine，不將整個 Go process 變成單執行緒。沒有 raw fork／clone 後執行 Go，沒有在 host goroutine setns，沒有新增 C／cgo helper。

## PID 1 與階段邊界

M1 child 最後直接 exec payload，所以 payload 是 namespace PID 1。尚未提供 init supervisor、一般 signals forwarding、orphan reaper、PTY、rootfs 或 network 隔離。Stdin 是 /dev/null，cwd=/，env 只有 PATH=/usr/bin:/bin。測試只執行專案可信 payload。Host 的 namespace／hostname／mount table 必須前後一致。

## NNP／capability spike

完整安全策略應在 filesystem setup 完成、payload exec 前設定；需確認作用於真正 exec 的 thread 與 exec 後的狀態。專用、不受 ptrace 的測試 helper 在 private mount namespace 先成功 mount／unmount，再設 NNP、從 bounding／effective／permitted／inheritable 移除 CAP_SYS_ADMIN，exec 後確認各 Cap* 與 NoNewPrivs，並觀察 mount 因 EPERM 被拒絕。M1 的實驗不構成 M6 完成標記，仍需處理 supplementary groups、完整 capability 清空、UID/GID、setuid 測試、seccomp 與跨 thread inheritance。

FD allowlist 在 PTRACE_EVENT_EXEC 停點讀取 `/proc/<host-pid>/fd`，確認此時只有 0／1／2；之後 Go payload 可以自行開 runtime FD，兩種 inventory 的意義不同。協定／timeout／exec 證據測試包含 EXECING 後直接 exit 0，及 host 測試 filter 拒絕 ptrace 兩個反例。

## 參考

- [Linux ptrace](https://man7.org/linux/man-pages/man2/ptrace.2.html)：SEIZE、TRACEEXEC、per-thread tracing 與 signal 停點。
- [Go LockOSThread](https://pkg.go.dev/runtime#LockOSThread)：init／main thread 與鎖定範圍。
- [Go Linux process creation](https://go.dev/src/syscall/exec_linux.go)：Pdeathsig 與 fork/exec 支援路徑；實測使用固定 Go 1.27.3。

實作與實測結果另記於 M1 evidence，未驗證項目不得標成通過。
