# ADR 0019 — Mamela が入れていない k3s のクラスタは、観測し、1 台ずつ上げることだけをする

- 状態: Proposed（2026-12-10）
- 日付: 2026-12-10
- 対象: ADR 0016（ノード拡張と汎用の通信の形）、0017・0018（capability と信用する Pome）、0013（削除）、0014（push での承認）。[既存のマシンを移す](../design/adopting-existing-machines.md)の 9、[k3s の運用](../design/k3s-operations.md)

## 文脈

`NodeK3s` は、Mamela が作るクラスタのためのものである。mamelet がバイナリ、unit、join token を書き、起動引数（`--disable=traefik` など）も Mamela が決める。server は 1 台を前提にしている。

一方、手で（upstream の install スクリプトで）作った k3s の HA クラスタを、作り直さずに Mamela に任せたい。server 3 台（embedded etcd）と agent、VIP で参加、traefik と metrics-server を使い、クラスタの中のもの（CSI、ArgoCD のアプリ）は別のリポジトリの ArgoCD が管理する。PVC のデータは失えない。このクラスタに `NodeK3s` を宣言すると、mamelet は unit を「手で変えたもの」と見て止まる（MAM-PLAN-0204）。止まらなかったとしても、unit と token を書き換え、traefik を消してしまう。

Mamela がこのクラスタでしたいことは一つで、k3s の版を、宣言どおりに、安全に上げることである。

## 決定

### 1. 新しい kind `NodeK3sExisting` と、拡張 `k3s-existing`

既存のクラスタの 1 台のメンバーを `NodeK3sExisting` で宣言する。spec はクラスタの名前、役割（server・agent）、join URL（VIP）、版、sha256（`mamela.sum` に任せてよい）だけである。token、config.yaml、unit、起動引数を表すフィールドはない。宣言から書けないものは、Mamela も書かない。

拡張は `k3s` とは別の名前（`k3s-existing`、Go の `internal/ext/k3sexisting`）にし、汎用の通信の形（ADR 0016 の `Revision.Ext`、`Report.Ext`）の部分を持つ。`k3s` に部分を足すと、`k3s` の操作がすべて「その部分を受け取る mamelet」を要するようになり（MAM-NODE-0104）、0.11.0 の mamelet の Mamela のクラスタが動かなくなる。別の拡張なら、`NodeK3s` の種類、通信、plan の golden は何も変わらない。版とダウンロードは `k3s` の Go のコードを使う（二つは一緒に動く）。

mamelet 0.12.0 から、報告がこの拡張を挙げる。古い mamelet のノードでは、plan が MAM-PLAN-0122 で更新を求める。

### 2. 宣言は、クラスタを 1 度に書く（K3s Pome 0.2.1）

```emel
home = K3s.Existing(
  name: "home",
  join: "https://k3s.example.internal:6443",
  servers: [k3s_1, k3s_2, k3s_3],
  agents: [k3s_4],
)
K3s.existing(nodes, home, K3s.release_pinned("v1.33.6+k3s1"))
```

- クラスタは全体で上げる。版上げの条件（server の数と etcd のメンバー、server が先）は、クラスタ全体の宣言からしか決まらない。そのため、メンバーを 1 台ずつ宣言する API にせず、`Existing` の値で全員を一度に書く。
- 宣言するものは版 1 つなので、`machine` のような effect（受け取る閉包）にしない。レシピに渡す狭い capability が要らない。`Release` は opaque で、`release(version, sha256)` か `release_pinned(version)` でしか作れない。
- `existing` は root の `nodes` を受け取り（ADR 0018 の信用する Pome）、クラスタのノードの上だけで `NodeK3sExisting` だけを開く。信用しない運用者は、`main` で `nodes.Extend(node, ["NodeK3sExisting"])` を開き、メンバーごとに `K3s.existing_on(ext, cluster, release)` を呼ぶ。
- 追加なので、版は patch（0.2.0 から 0.2.1。[releasing](../releasing.md) の決まり）。

### 3. 観測は読み取りだけで、token とアドレスを出さない

mamelet が報告するもの（MAM-PLAN-0127 で plan に出す）:

| もの | 読み方 |
|---|---|
| バイナリ | `/usr/local/bin/k3s` の sha256 と `k3s --version` |
| unit | `/etc/systemd/system/k3s.service`、なければ `k3s-agent.service`。ExecStart のモード（server・agent）、`--server`、`--cluster-init`。書いたもの（install スクリプトの形・mamelet の形・その他）は報告するだけで、判定しない |
| config.yaml | 最上位の `server` と `cluster-init` だけ |
| 動いているか | `systemctl show`。バイナリより古いプロセスか |
| Kubernetes ノード | server は自分の kubeconfig で全ノード、agent は kubelet の kubeconfig で自分のノード |
| etcd（server） | server の etcd のクライアント証明書で、ローカルの etcd のメンバー一覧と各メンバーの `/health`。名前、healthy、learner だけ |
| 版上げの記録 | mamelet の状態ディレクトリの `k3s-existing-upgrade.json`（途中か、失敗か） |

token ファイルと unit の環境ファイル（`k3s.service.env`、token を含みうる）は開かない。unit の ExecStart に `--token` があっても、モード・`--server`・`--cluster-init` 以外は持ち出さない。fingerprint も出さない（token が短ければ、hash から当てられる）。エラー文の IPv4 アドレスは `<address>` に置き換える（plan は PR のコメントになりうる）。

### 4. 版上げ（`k3s.upgrade-existing`、MAM-POL-0216）

plan は、次をすべて満たすメンバー 1 台だけに版上げを出す。満たさなければ、理由のコードで待つか止まる。

1. メンバーが宣言どおり（MAM-PLAN-0206）: バイナリと unit がある、unit のモードが役割と同じ、`--server`（か config.yaml の `server`）が join URL と同じ（agent は必ずどちらかに書いてある）、server の見るノードにマシンと同じ名前のものがある、宣言の sha256 なのに古いプロセスが動いていない。**どれかのメンバーが違えば、クラスタのどのメンバーも上げない。**
2. どのメンバーにも、同じ版への失敗の記録がない（MAM-PLAN-0207）。途中の記録があれば待つ（MAM-PLAN-0125）。
3. 版は、動いている版（Kubernetes ノードの報告、なければバイナリ）から、戻らず、minor を 1 つまでしか進めない（MAM-PLAN-0208）。
4. ほかのメンバーが observe-only・保護でない（MAM-PLAN-0209）。自分が observe-only なら、plan は変更を示して拒否する（MAM-POL-0312）。mamelet には許可を出さない（`Protect`）。
5. 全メンバーが新しく報告している。順番: server が名前の順に 1 台ずつ、全 server が宣言の版で動いてから agent が名前の順に 1 台ずつ（MAM-PLAN-0124）。
6. 全メンバーの Kubernetes ノードが、どの server から見ても Ready。server を上げるときは、どの server から見ても etcd のメンバーが宣言した server の数ちょうどで、learner がなく、全員 healthy（MAM-PLAN-0125）。数が違うのは宣言の問題として止める（MAM-PLAN-0206）。

承認するのは plan の diff にある値で、許可はそれだけを持つ: 版、sha256、置き換えるバイナリの sha256（plan が見たもの）、unit の名前、server では etcd のメンバー数とスナップショットの名前。plan の観測と違えば許可を出さない。削除を含まないので、ほかの版上げと同じく、`sync = "push"` の push でも承認されうる。

mamelet は、許可を受けると次の順に進む。どこで止まっても、それまでに変えたものを示す。

1. 確かめる（何も変えずに断る: Refused）: 失敗の記録がない、unit の名前とモードが許可どおり、バイナリが plan の見たもの、k3s が動いて自分のノードが Ready、server は etcd がメンバー数ちょうどで全員 healthy。
2. 版のバイナリを取り、sha256 を確かめる（失敗: 何も変えていない）。
3. server は、もう一度 2 を確かめ、`k3s etcd-snapshot save --name mamela-pre-upgrade-<版>` を取る（失敗: 何も変えていない）。server の版上げごとに、その server の上で直前に取る。
4. 今のバイナリを `/usr/local/bin/k3s.mamela-previous` に残し、記録（途中、期限つき）を書き、バイナリを置き換え（rename）、unit を再起動する。
5. 5 分のうちに、unit が新しいバイナリで動き、自分のノードが新しい版で Ready、server は etcd がメンバー数ちょうどで全員 healthy になるのを待つ。なれば記録を消して Done。
6. ならなければ、前のバイナリに戻して再起動し、3 分待ち、記録を「失敗」にする（Failed）。plan は以後、同じ版への版上げをクラスタ全体で止める（MAM-PLAN-0207）。

mamelet が途中で止まったとき（kill、電源断）は、次の回の始めに、記録から続きを決める（`Recover`）: 置き換える前なら記録を消す、新しい版で健全なら記録を消す、期限を過ぎても健全でなければ戻して「失敗」にする。

k3s の再起動は Pod を止めない（install スクリプトの unit は `KillMode=process` で、containerd とコンテナは動き続ける）。そのため既定では cordon も drain もしない。plan の diff は、何が再起動し（kubelet、server では API server と etcd のメンバー、残る etcd のメンバー数）、何が変わらないかを言う。

### 5. 安全の約束（不変条件）

- Mamela は token を作らず、読まず、書かない。config.yaml と unit を書かない。起動引数を足さない。入れ直さない。ノードを cordon・drain・削除しない（`remove-k3s-node` はこの kind にない）。マニフェストを置かない（`NodeK3sManifest` は `NodeK3s` の server だけ）。
- 書くのは `/usr/local/bin/k3s`、`/usr/local/bin/k3s.mamela-previous`、mamelet の状態ディレクトリの記録だけ。実行するのは `systemctl show`・`systemctl restart <unit>`、`k3s --version`、`k3s kubectl get`、`k3s etcd-snapshot save` だけ。
- 1 回の plan で、1 つのクラスタのメンバーを高々 1 台しか上げない。server は全員が健全で etcd が完全なときだけ。
- 失敗は、人が見るまで次へ進まない。
- メンバーのマシンの再起動（プロバイダーの変更）も、クラスタの中で 1 台ずつ、健全なあいだだけ（agent が先、server が最後）。
- 宣言から外しても、何も変えない。

## 結果

- 手で作った HA クラスタを、作り直さずに Mamela の宣言に載せ、まず observe-only で観測を確かめ（plan は変更を示して拒否する）、外したあと 1 台ずつ上げられる。
- `NodeK3s` のクラスタ、その通信、golden は変わらない。node provider のマニフェストの digest は変わる（新しい kind）ので、この版の前に作った plan の承認は使えない。

## まだないもの

- **cordon・drain の宣言（既定は off）:** agent には admin の kubeconfig がなく、server から行う必要がある。今は、再起動で Pod が止まらないことに頼る。
- **arm64 の sha256:** 宣言の sha256 は 1 つ（linux/amd64）で、`NodeK3s` と同じ制限。
- **Kubernetes のノード名がマシンの名前と違うクラスタ:** 今は止まる（MAM-PLAN-0206）。
- **join URL を環境ファイル（`K3S_URL`）だけに持つ agent:** 環境ファイルを読まないので止まる。
- **実機での確認:** etcd のメンバー一覧と `/health` は、k3s の embedded etcd の HTTP gateway（`/v3/cluster/member/list`）を使う。テストは偽物で、実際のクラスタではまだ試していない。読めなければ plan は待つ（安全な側）。
- **失敗の記録を消す操作:** 今はノードで人がファイルを消すか、別の版を宣言する。`mamela act` の明示操作にできる。
- **スナップショットの片付け:** `mamela-pre-upgrade-*` は k3s の保持の設定に任せる。
- **時間:** ダウンロード、スナップショット、5 分の待ち、戻すときの 3 分は、Control Plane が結果を待つ 10 分に収まる想定である。超えたら apply は結果不明になり、次の plan が観測し直す。
- **config.yaml.d** は読まない。

## 代わりに考えたもの

- **`NodeK3s` に「引き継ぐ」フラグを足す:** 種類・通信・golden を共有すると、Mamela の作るクラスタの約束（unit と token を書く）と、既存のクラスタの約束（書かない）が 1 つの kind に混ざる。分けた。
- **system-upgrade-controller にクラスタの中から上げさせる:** [k3s の運用](../design/k3s-operations.md)と同じ理由で採らない（バイナリの持ち主が 2 つになる）。ただし、このクラスタでは ArgoCD がクラスタの中を持つので、Mamela はクラスタの中に何も置かない。
- **クラスタを 1 つのリソースにする:** 承認と許可はノードごと（mamelet ごと）なので、メンバーごとのリソースにし、クラスタの条件は plan が同じクラスタのメンバーをまとめて見る。
