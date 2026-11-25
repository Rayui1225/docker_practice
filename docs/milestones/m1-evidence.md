# M1 驗收紀錄

狀態：完成。2026-11-18（Asia/Taipei），相同來源已通過 WSL2 與專用 Linux VM 的 M0＋M1 完整 smoke。

## 實際環境與入口

| 項目 | WSL2 | VM |
| --- | --- | --- |
| Distribution | Ubuntu 24.04.1 LTS | Ubuntu 24.04.2 LTS |
| Kernel | 6.18.33.2-microsoft-standard-WSL2 | 6.17.0-20-generic |
| 架構／Go | amd64／1.27.3 | 同左 |
| 工作副本 | /root/gocontainer-m0 | /home/rayui/gocontainer-m0 |
| Build／check | WSL 預設 root | rayui，一般使用者 |
| Integration | root | sudo；報告 ownership 歸還 rayui |
| 最終 smoke（Asia/Taipei） | 2026-11-18 21:49:04–21:49:07 | 2026-11-18 21:50:02–21:50:11 |

```sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
# 只跑 M1，不需要 cgroup parent：
make integration-m1
```

Smoke 通過 build、gofmt、go vet、無特權 Go／Python tests、M0 回歸九組案例及 M1 驗收。M1 runner 的 13 組 CLI／matrix 包裝案例全部通過；其中 bootstrap test binary 實際執行九組 TestM1 測試（另有兩個共用 unit tests），沒有 skip。

目前工作內容基於 Git commit `41e589e7cc4319b6e83e86f21fda80088106101b`，M1 尚未提交。各環境 report 的 `sourceFiles` 保存本次程式、測試、Makefile、工具清單與腳本 SHA-256；已逐一核對 WSL、VM 與 Windows 工作區來源一致。日後提交時仍應以 manifest 識別本次實測程式，避免將 base commit 誤認為包含 M1。

## 原始輸出

- WSL：[smoke](evidence/m1/wsl/smoke.log)、[report JSON](evidence/m1/wsl/report.json)、[bootstrap 測試輸出](evidence/m1/wsl/bootstrap-tests.log)、[M0 回歸](evidence/m1/wsl/m0-report.json)、[mount 基線](evidence/m1/wsl/mountinfo.txt)。
- VM：[smoke](evidence/m1/vm/smoke.log)、[report JSON](evidence/m1/vm/report.json)、[bootstrap 測試輸出](evidence/m1/vm/bootstrap-tests.log)、[M0 回歸](evidence/m1/vm/m0-report.json)、[mount 基線](evidence/m1/vm/mountinfo.txt)。
- Windows：[原生執行 unit tests](evidence/m1/windows/tests.log)、[run 平台拒絕](evidence/m1/windows/run.txt)。使用固定 WSL Go 交叉編譯後在 Windows 執行；有效 Windows command path 仍回 unsupported platform／125。linux/arm64 完成交叉編譯，未宣稱在 arm64 實機執行。

公開 CLI 實測包含 echo、exit 7、找不到／無法執行指令、argv 不經 host shell 展開、payload env allowlist、無效 hostname／相對路徑／缺少分隔符號、直接呼叫內部入口與非 root 執行的拒絕行為。

## M1 spec 驗收矩陣

| ID | 結果 | 實際證據 |
| --- | --- | --- |
| M1-01 | Pass | Build／doctor bootstrap，兩環境皆成功 |
| M1-02 | Pass | Re-exec TestMain child，再 exec payload，最終 helper getpid()=1 |
| M1-03 | Pass | READY 握手暫停時比較 pid／uts／mnt／ipc namespace identity，四者皆不同 |
| M1-04 | Pass | Payload hostname=m1-test，host hostname 前後相同 |
| M1-05 | Pass | Parent 在 READY 以 channel 握手保留 barrier，marker 不存在；釋放後才建立 |
| M1-06 | Pass | Child 私有 tmpfs 的檔案在 host 不可見；正常退出及 mount 後注入 setup failure 均無 host mount 殘留 |
| M1-07 | Pass | Echo／exit 0／exit 7；host 在已確認 exec 後送 SIGKILL，得到 signal=9／exit 137 |
| M1-08 | Pass | ENOENT／ENOTDIR 回 127，EACCES 回 126；均未宣告 ExecConfirmed |
| M1-09 | Pass | Setup error、READY 前 exit 0、錯版／錯序／超長／截斷／未知欄位／控制 EOF 均有界失敗 |
| M1-10 | Pass | Ready／exec stall 在 150ms setup timeout 後回收 child；1.5 秒 payload 不受 1 秒 setup timeout 影響 |
| M1-11 | Pass | CFG 發送前與 READY 等待 START 時殺掉 harness parent，child 被回收，marker 未出現 |
| M1-12 | Pass | Kernel exec 停點只見 FD 0／1／2；最終 env 只有 PATH，cwd=/，stdin 為 EOF |
| M1-13 | Pass | 連續 20 次成功／setup failure 循環後無可 wait child，host mount table 回基線 |

額外反例也通過：child 傳 EXECING 後直接 exit 0（含 status EOF）時，缺少 kernel exec event，必須回 125；測試 helper 的 filter 真正拒絕 parent ptrace 時，START 不放行、marker 不出現。

## NNP／capability spike

專用 helper 不受 ptrace，使用 private mount namespace。先實際 mount／unmount 成功，再設 NNP、移除 CAP_SYS_ADMIN，exec 後檢查 thread status 與 mount 結果。兩環境輸出一致：

| 欄位 | 初始 | 套用後與 exec 後 |
| --- | --- | --- |
| NoNewPrivs | 0 | 1 |
| CapEff／CapPrm／CapBnd | 000001ffffffffff | 000001ffffdfffff |
| CapInh／CapAmb | 0000000000000000 | 0000000000000000 |
| mount | 套用前成功 | exec 後 EPERM |

測試驗證所有 Cap* 中 CAP_SYS_ADMIN bit 均未保留；這是選定 capability／NNP 的 inheritance spike，沒有宣稱已實作完整 drop、setuid 提權測試或 M6 policy。Go payload 啟動後會自行開啟 runtime FD，因此 log 中執行後 inventory 的 `[0,1,2,3,5,6]` 不代表 bootstrap FD 外洩；allowlist 的驗證位置是 payload 首個 userspace 指令前的 exec event 停點。

## 原理與限制

Kernel 提供 namespace 建立、private mount propagation、parent-death signal、exec event 與 wait 狀態。程式負責受限 argv／hostname、versioned framing、READY／START barrier、期限、單一 wait owner、錯誤分類、FD allowlist 與失敗清理。EXECING 後 exit 0、host ptrace 拒絕、setup 後 mount failure，是可推翻「看似成功就是成功」假設的實測反例。

Production `run` 只新增 stdlib 程式碼，沒有 C／cgo helper 或外部 runtime。它需要 host 允許 parent trace 自己的 child；tracing 在 exec event 後 detach，詳見 [ADR 0001](../adr/0001-bootstrap-and-exec.md)。Payload 仍是 rootful PID 1，共用 host filesystem 與 network，未套用正式安全策略。Rootfs、init supervisor／signal forwarding／orphan reaper、cgroup workload 限制仍留給後續 milestone。
