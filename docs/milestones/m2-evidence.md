# M2 驗收紀錄

狀態：完成。2026-11-25（Asia/Taipei），相同來源已通過 WSL2 與 Linux VM 的 M0＋M1＋M2 完整 smoke。

M1 已先提交並推送為 `250a9136e31f72bdaa9e2fbcdfcf8832f8fc618d`。本次 M2 為基於該 commit 的工作區變更；實測版本由 report 的 source SHA-256 manifest 識別。

## 環境與命令

| 項目 | WSL2 | VM |
| --- | --- | --- |
| Distribution | Ubuntu 24.04.1 LTS | Ubuntu 24.04.2 LTS |
| Kernel | 6.18.33.2-microsoft-standard-WSL2 | 6.17.0-20-generic |
| 架構／Go | amd64／1.27.3 | 同左 |
| BusyBox | 固定 SHA-256 的 1.35.0 static amd64 | 同左 |
| 工作副本 | /root/gocontainer-m0 | /home/rayui/gocontainer-m0 |
| Build/check | WSL 預設 root | rayui，一般使用者 |
| 最終 smoke（Asia/Taipei） | 2026-11-25 22:37:18–22:37:25 | 2026-11-25 22:39:43–22:39:57 |

```sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
# 只驗收 M2：
make integration-m2
```

兩邊均通過 build、gofmt、go vet、無特權 Go tests、五項 Python 素材測試、M0 九組回歸，以及 M1／M2 各 15 組 CLI／matrix 包裝案例。M2 matrix 實際執行六個 Go TestM2 測試群組，含七個 rootfs acquisition failure 子案例；沒有 skip。

## 原始輸出與版本核對

- WSL：[完整 smoke](evidence/m2/wsl/smoke.log)、[M2 report](evidence/m2/wsl/report.json)、[bootstrap tests](evidence/m2/wsl/bootstrap-tests.log)、[M1 回歸](evidence/m2/wsl/m1-report.json)、[M0 回歸](evidence/m2/wsl/m0-report.json)、[host mount 基線](evidence/m2/wsl/mountinfo.txt)。
- VM：[完整 smoke](evidence/m2/vm/smoke.log)、[M2 report](evidence/m2/vm/report.json)、[bootstrap tests](evidence/m2/vm/bootstrap-tests.log)、[M1 回歸](evidence/m2/vm/m1-report.json)、[M0 回歸](evidence/m2/vm/m0-report.json)、[host mount 基線](evidence/m2/vm/mountinfo.txt)。
- Windows：[unit tests](evidence/m2/windows/tests.log)、[平台拒絕](evidence/m2/windows/run.txt)。由固定 WSL Go 交叉編譯後原生執行，合法 Windows rootfs／command path 得到 unsupported platform／125。linux/arm64 完成交叉編譯，未宣稱 arm64 實機通過。

已核對兩環境 `sourceFiles` 中所有程式、測試、Makefile、腳本與工具清單 SHA-256，均與本地工作區一致。歷史 M1 report 保留原樣；本次回歸的 public CLI 已使用 M2 必填 rootfs，M1 純機制測試仍限 integration-only host-root harness。

## M2 spec 驗收矩陣

| ID | 結果 | 實際證據 |
| --- | --- | --- |
| M2-01 | Pass | CLI 缺 rootfs／host root 拒絕；缺目錄、source symlink、proc symlink 在準備階段拒絕 |
| M2-02 | Pass | Static helper PID=1、cwd=/；proc 數字目錄只有 1；BusyBox ps 只顯示 helper 與當次 ps |
| M2-03 | Pass | Host `/run` marker、host PID proc、oldroot、cwd／proc-root traversal 均無法讀回 host marker |
| M2-04 | Pass | 故意傳入 non-CLOEXEC host directory FD 200+，bootstrap 確認實際繼承；exec 停點僅 0／1／2，payload fchdir 失敗；directory stdout 被拒 |
| M2-05 | Pass | 最終 mount inventory 僅 root、proc、dev、tmp 四個掛載；proc flags、tmp mode 1777、五種 char device major/minor／mode／讀寫與 stdio symlinks 通過 |
| M2-06 | Pass | pid／uts／mnt／ipc／net identities 均不同；只見 UP 的 lo，127.0.0.1 echo 成功，host listener 與 TEST-NET 外部目的地不可達 |
| M2-07 | Pass | Host hostname／mount table 前後一致；host marker 與 user rootfs 保留，source proc／dev／tmp 仍為原有空目錄 |
| M2-08 | Pass | workspace／bind／proc／tmp／dev／pivot／oldroot-detach 七個位置失敗，無 payload marker 或 host mount 殘留 |
| M2-09 | Pass | 第一個 run 在 READY 保留 barrier 時第二個同 rootfs run 立即失敗；退出後可重用；path 被替換時因 inode 不符拒絕 |
| M2-10 | Pass | Exit 7／127／126 正確；ready／exec stall 有界失敗；1.5 秒 payload 不受 1 秒 setup timeout 影響；CFG 前與 READY 時殺 parent，child 回收且 marker 未建立 |
| M2-11 | Pass | 二十輪成功／pivot failure 後無可 wait child、host mount table 回基線、source 保留；workspace 完全不建立於 host |
| M2-12 | Pass | 兩環境完整 M0／M1／M2 smoke 通過；VM 一般使用者 build/check 通過 |

公開 CLI 亦測了含空白的 rootfs path、argv 不經 host shell 展開、env allowlist、invalid hostname／relative command／missing separator、非 root 與 internal entry 拒絕。

## 核心觀察

兩邊 helper 報告一致：

```text
PID=1, hostname=m2-test, cwd=/, env=[PATH=/usr/bin:/bin]
proc PIDs=[1]
mounts: /, /proc(proc), /dev(tmpfs), /tmp(tmpfs)
devices: null=1:3, zero=1:5, full=1:7, random=1:8, urandom=1:9
interfaces=[lo], loopback UP=true, loopback echo=true
host marker readable=false, host PID proc visible=false
cwd escape=false, oldroot present=false, leaked directory usable=false
host listener reachable=false, external reachable=false
```

Rootfs dir FD 從 parent 繼承時仍參照 parent mount；實作初期直接拿它 bind 得到 EINVAL。修正後在 child namespace 重新開啟路徑、比對 dev/inode，再以 child FD bind。測試會在 parent 已開啟 source 後替換該 path，確認不是盲目重新解析路徑。

Workspace 改用 child 私有 tmpfs，因此沒有 parent SIGKILL 後遺留 host 暫存目錄的問題。這個 workspace 在 oldroot detach 時消失；payload 的 `/tmp` 是另一個 tmpfs，正常退出也不留下 source tmp 檔案。

## 原理與階段界線

Kernel 提供 namespaces、bind／proc／tmpfs mounts、pivot_root、oldroot detach、flock 與 CLOEXEC。程式負責 pinned identity、準備順序、FD 錨定路徑、有限的裝置清單、READY／START、錯誤分類與單一 wait owner。Path 替換、FD 200+、七階段失敗與 parent SIGKILL 是可推翻目前邊界假設的反例測試。

本階段只執行可信 rootfs／payload。PID 1 supervisor、一般信號轉送／orphan reaping、workload cgroup、完整 UID/GID／capability／NNP／seccomp、OverlayFS 與外部網路均未在 M2 宣告完成。設計細節見 [ADR 0002](../adr/0002-rootfs-and-mount-boundaries.md)。
