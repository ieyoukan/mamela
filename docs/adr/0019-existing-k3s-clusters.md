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

mamelet 0.12.0 から、報告がこの拡張を挙げる。古い mamelet のノードでは、plan が MAM-PLAN-0122 で更新を求める。ただし 0.12.0 は k3s の etcd を読めない（下の 3 の「etcd の読み方」。gRPC だけのポートに HTTP で聞いていた）ので、server の plan は MAM-PLAN-0125 で待ち続ける。server を上げるには mamelet 0.12.1 以降にする。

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

> 追記（K3s Pome 0.3.0、[ADR 0022](0022-narrowed-node-capabilities.md)）: `existing` は root ではなく、main が `nodes.Nodes` で絞った `use Mamela.SomeNodes` を受け取る。`with k3s = nodes.Nodes([k3s_1, k3s_2, k3s_3, k3s_4], ["NodeK3sExisting"]) { K3s.existing(k3s, home, K3s.release_pinned("v1.33.6+k3s1")) }`。版上げは `servers`・`agents` に書いた順に進む。

- クラスタは全体で上げる。版上げの条件（server の数と etcd のメンバー、server が先）は、クラスタ全体の宣言からしか決まらない。そのため、メンバーを 1 台ずつ宣言する API にせず、`Existing` の値で全員を一度に書く。
- 宣言するものは版 1 つなので、`machine` のような effect（受け取る閉包）にしない。レシピに渡す狭い capability が要らない。`Release` は opaque で、`release(version, sha256)` か `release_pinned(version)` でしか作れない。
- `existing` は root の `nodes` を受け取り（ADR 0018 の信用する Pome）、クラスタのノードの上だけで `NodeK3sExisting` だけを開く。信用しない運用者は、`main` で `nodes.Extend(node, ["NodeK3sExisting"])` を開き、メンバーごとに `K3s.existing_on(ext, cluster, release)` を呼ぶ。
- 追加なので、版は patch（0.2.0 から 0.2.1。[releasing](../releasing.md) の決まり）。

### 3. 観測は読み取りだけで、token とアドレスを出さない

mamelet が報告するもの（MAM-PLAN-0127 で plan に出す）:

| もの | 読み方 |
|---|---|
| バイナリ | `/usr/local/bin/k3s` の sha256 と `k3s --version` |
| unit | `/etc/systemd/system/k3s.service`、なければ `k3s-agent.service`。ExecStart のモード（server・agent）、`--server`、`--cluster-init`。書いたもの（install スクリプトの形・mamelet の形・その他）は報告するだけで、判定しない。install スクリプトの形は `Description=Lightweight Kubernetes`、`Documentation=https://k3s.io`、ExecStart が `/usr/local/bin/k3s` のもの（環境ファイルや制限の行は、スクリプトの版と引数で変わるので見ない） |
| config.yaml | 最上位の `server` と `cluster-init` だけ |
| 動いているか | `systemctl show`。バイナリより古いプロセスか |
| Kubernetes ノード | server は自分の kubeconfig で全ノード、agent は kubelet の kubeconfig で自分のノード |
| etcd（server） | server の etcd のクライアント証明書（`tls/etcd/server-client.crt`）と etcd の CA（`server-ca.crt`）で読む。ローカルのメンバー一覧と、ローカルのメンバーの `/health` は、k3s が etcd の HTTP の API を出す `https://127.0.0.1:2382`（etcd の `listen-client-http-urls`。loopback だけ）から。各メンバーの状態は、一覧のクライアント URL（`:2379`。gRPC だけを話す）に gRPC の `Maintenance/Status` を 1 回（HTTP/2）。報告するのは名前、healthy、learner だけ（下の「etcd の読み方」） |
| 版上げの記録 | mamelet の状態ディレクトリの `k3s-existing-upgrade.json`（途中か、失敗か） |

**etcd の読み方。** k3s の embedded etcd のクライアントポート（2379）は gRPC だけを話す（HTTP/1 の POST は EOF、HTTP/2 の GET `/health` は 415 と `grpc-status 3`）。HTTP の API（JSON の gateway と etcd 自身の `/health`）は、k3s が別に開く `https://127.0.0.1:2382` にあり、loopback にしか bind しない。ほかのメンバーのそれには届かない。そこで mamelet は次のように読む。どの呼び出しも 5 秒まで（`EtcdCallTimeout`）、メンバーは 9 まで（`MaxEtcdMembers`。多ければ読まない）。

1. ローカルの gateway に `POST /v3/cluster/member/list`（本体 `{}`）。名前、ID、learner、クライアント URL と、答えたメンバーの ID（`header.member_id`）を得る。読めなければ、etcd は読めない（ローカルのメンバーも、ほかのメンバーも healthy と言わない）。
2. ローカルの gateway に `GET /health`。etcd 自身の判定で、ローカルのメンバーに leader があり、linearizable な読み取りに答えるとき `{"health":"true"}`。
3. 各メンバー（自分も）の最初の https のクライアント URL に、gRPC の unary 呼び出し `POST /etcdserverpb.Maintenance/Status`（`content-type: application/grpc`、`te: trailers`、本体は 5 バイトの枠〔フラグ 0 と長さ 0〕と空の `StatusRequest`）を、Go の `net/http` の HTTP/2（TLS、ALPN `h2` だけ）で送る。答えは、HTTP 200、gRPC の content-type、圧縮していない 1 つの枠（64 KiB まで、余りなし）、trailer（本体のない答えではヘッダー）の `grpc-status` が 0 でなければならない。本体の `StatusResponse` から、`header.member_id`（1 の中の 2）、`leader`（4）、`errors`（8）、`isLearner`（10）だけを、小さな protobuf の読み手で読む（ほかのフィールドは飛ばし、知っているフィールドの wire type が違えば読めないとする）。gRPC と etcd のクライアントのライブラリには依存しない。
4. メンバーが healthy なのは、Status が成功し、答えた ID が一覧の ID と同じで、`errors` がなく（alarm、no leader）、leader が 0 でなく、その leader がローカルのメンバーの leader と同じで、それが一覧のメンバーであるとき。ローカルのメンバーは、そのうえ `/health` が true であること。ローカルの Status が読めなければ、ほかのメンバーが一致して従う leader を使う（一致しなければ、誰も healthy でない）。

etcd のメンバーが宣言の server と名前でちょうど同じで、learner がなく、全員 healthy なときだけ、etcd は健全である。plan の確認、版上げの前の 3 回の確認、待つあいだ、戻す前、`Recover` は、どれもこの同じ読み方（`look`）を使う。ローカルのメンバーが答えないとき（再起動の直後など）は、前に読んだメンバーのクライアント URL と ID（版上げの記録に残る。報告しない）に Status だけを聞き、ID が同じで、答えたメンバーが一致して従う leader のあるものを healthy とする。

k3s の設定（unit、`config.yaml`、`config.yaml.d`）が etcd の `listen-client-http-urls` を書いていれば（`etcd-arg`）、mamelet は gateway の場所を推測せず、etcd を読めないとする。unit の `--config`（`-c`）が既定（`/etc/rancher/k3s/config.yaml`）でない別のファイルを指すときも同じで、版上げの空き容量の確認も断る。

token ファイルと unit の環境ファイル（`k3s.service.env`、token を含みうる）は開かない。unit の ExecStart に `--token` があっても、モード・`--server`・`--cluster-init` 以外は持ち出さない。join URL（`--server` と config.yaml の `server`）も、そのままは報告せず、sha256 だけを報告する（アドレスでありうる）。plan はそれを宣言の join URL の sha256 と比べ、「宣言の join URL に参加している」か「別の URL に参加している」かだけを言う。fingerprint も出さない（token が短ければ、hash から当てられる）。エラー文の IPv4・IPv6 アドレスは `<address>` に、URL・名前解決・接続・証明書の名前に出るホスト名は `<host>` に置き換える（plan は PR のコメントになりうる）。etcd のメンバーのクライアント URL は、mamelet の記録（ノードの上だけ）に残し、報告しない。

### 4. 版上げ（`k3s.upgrade-existing`、MAM-POL-0216）

plan は、次をすべて満たすメンバー 1 台だけに版上げを出す。満たさなければ、理由のコードで待つか止まる。

1. メンバーが宣言どおり（MAM-PLAN-0206）: バイナリと unit がある、unit のモードが役割と同じ、`--server`（か config.yaml の `server`）が join URL と同じ（agent は必ずどちらかに書いてある）、server の見るノードにマシンと同じ名前のものがある、宣言の sha256 なのに古いプロセスが動いていない。**どれかのメンバーが違えば、クラスタのどのメンバーも上げない。**
2. どのメンバーにも、同じ版への失敗の記録がない（MAM-PLAN-0207）。途中の記録があれば待つ（MAM-PLAN-0125）。
3. 版は、全メンバーの動いている版（Kubernetes ノードの報告、なければバイナリ）から決める（MAM-PLAN-0208）: どのメンバーの版より古くない、いちばん古いメンバーの minor の 1 つ上まで、メンバーの版がそろっていないあいだは、いちばん新しいメンバーの版（途中の版上げを終える）だけ。`k3s --version` が pre-release（`v1.33.6-rc1+k3s1`）を言えば、版とみなさない。
4. ほかのメンバーが observe-only・保護でない（MAM-PLAN-0209）。自分が observe-only なら、plan は変更を示して拒否する（MAM-POL-0312）。mamelet には許可を出さない（`Protect`）。
5. 全メンバーが新しく報告している。順番: server が 1 台ずつ、全 server が宣言の版で動いてから agent が 1 台ずつ、それぞれ宣言した順（`K3s.Existing` の `servers`・`agents` の順。K3s 0.3.0 が `spec.order` に書く。書かない K3s 0.2 は名前の順。[ADR 0022](0022-narrowed-node-capabilities.md) の 5）（MAM-PLAN-0124）。
6. 全メンバーの Kubernetes ノードが、どの server から見ても Ready。server を上げるときは、どの server から見ても etcd のメンバーが**名前で**宣言した server とちょうど同じで（k3s はメンバーを `<ノード名>-<16 進 8 桁>` と名づける。各 server にメンバーが 1 つ、どの server のでもないメンバーがない）、learner がなく、全員 healthy（MAM-PLAN-0125）。違うのは宣言の問題として止める（MAM-PLAN-0206）。
7. この plan がクラスタのどのメンバーのマシンも再起動しない（MAM-PLAN-0124）。逆に、マシンの再起動は、クラスタのどのメンバーにも版上げの記録（途中・失敗）があるあいだは待つ（MAM-PLAN-0125）。マシンの再起動と k3s の再起動は、同じ plan に入らない（マシンが先）。

承認するのは plan の diff にある値で、許可はそれだけを持つ: 版、sha256、置き換えるバイナリの sha256（plan が見たもの）、unit の名前、server では宣言した server の名前（etcd のメンバー全体）とスナップショットの名前。plan の観測と違えば許可を出さない。削除を含まないので、ほかの版上げと同じく、`sync = "push"` の push でも承認されうる。

mamelet は、許可を受けると次の順に進む。どこで止まっても、それまでに変えたものを示す。

1. 確かめる（何も変えずに断る: Refused）: 失敗の記録がない、unit の名前とモードが許可どおり、バイナリが plan の見たもの、k3s が動いて自分のノードが Ready、server は自分が許可の server に入っていて、etcd のメンバーが名前で宣言の server とちょうど同じで全員 healthy。空きの容量: バイナリのファイルシステムに、バイナリ 3 つ分（新しい版、残す前の版、戻すときの写し）を書いても 64 MiB とその 5% が残る。server はスナップショットのファイルシステム（config.yaml の `etcd-snapshot-dir`、なければ既定）にも、それに etcd のデータベースの 2 倍を足した分。
2. 版のバイナリを取り（10 分まで）、sha256 を確かめる（失敗: 何も変えていない）。
3. server は、もう一度 1 の健全さを確かめ、`k3s etcd-snapshot save --name mamela-pre-upgrade-<版>` を取る（5 分まで。失敗: 何も変えていない）。server の版上げごとに、その server の上で直前に取る。
4. 今のバイナリを `/usr/local/bin/k3s.mamela-previous` に残し、記録（途中、期限つき。etcd のメンバーのクライアント URL も）を書く。**再起動の直前に、もう一度健全さを確かめ**（スナップショットと写しに数分かかりうる）、だめなら記録を消して断る。バイナリを置き換え（rename）、unit を再起動する。
5. 5 分のうちに、unit が新しいバイナリで動き、自分のノードが新しい版で Ready、server は自分の etcd のメンバーと、ほかの全メンバーが healthy になるのを待つ。なれば記録を消して Done。
6. ならなければ失敗（Failed）で、plan は以後、クラスタ全体の版上げを止める（MAM-PLAN-0207。どの版の失敗でも、記録を人が消すまで。別の版を宣言しても消えず、mamelet も別の版の失敗の記録の上に版上げをしない）。**記録は、戻す前に「失敗」にする**（戻す途中で止まっても失敗が残り、`Recover` は失敗の記録に触らない）。**記録を書けなければ、戻さず、再起動もしない**（記録は「途中」のまま残り、次の回の `Recover` が決める）。そのうえで、問題が**このノード**にあるとき（unit が動かない、自分のノードが Ready でない、自分の etcd のメンバーが healthy でない）だけ戻す。戻すのも再起動なので、server では**再起動の直前に、ほかの etcd のメンバーが全員 healthy で、メンバーが宣言どおりか**を確かめ、そうでなければ戻さず、再起動しない（quorum を失いうる）。ローカルの etcd が答えなければ、記録したほかのメンバーのクライアント URL に直接 gRPC の Status を聞く（3 の「etcd の読み方」）。ほかのメンバーだけが健全でないときは、新しい版のまま何も再起動しない。戻したら 3 分待つ。戻すための再起動が失敗したら、そう記録する（「再起動した」とは言わない）。

待つあいだに mamelet が止められたとき（SIGTERM など、`ctx` が終わった）は、何も決めず、何も記録しない。記録は「途中」のまま残り、次の回の `Recover` が続きを決める（止める途中で失敗と決めて、クラスタを止めたり、再起動に失敗したまま「戻した」と書いたりしない）。

mamelet が途中で止まったとき（kill、電源断）は、次の回の始めに、記録から続きを決める（`Recover`）: 置き換える前（バイナリが前の版で、プロセスがそれより新しい）なら記録を消す。新しい版で健全なら記録を消す。期限を過ぎても健全でなければ 6 と同じく失敗にする（戻すのは、このノードが問題で、ほかのメンバーが健全なときだけ）。**古いプロセスがまだ動いている**（置き換えたあと、再起動する前に止まった）とき、**バイナリが前の版でも新しい版でもない**（人が置き換えた）ときは、置き換えも再起動もせず、失敗として記録して止める。**ノードがいま observe-only か保護**なら、`Recover` は何も再起動せず、失敗として記録するだけである。`Recover` は revision を取る前に走るので、mamelet は最後に見た revision の印（部分の `held`。Control Plane の `Protect` が付ける）を版上げの記録に書いておき、それに従う。

Control Plane は、この許可の結果を約 49 分待つ（node provider の汎用の `Grant.Wait`。上限 2 時間。ほかの操作は 10 分のまま）。値は各段の上限から計算する（`UpgradeWorstCase`、約 39 分）: ダウンロード 10 分、スナップショット 5 分、再起動 2 回（各 2 分）、待ち 5 分と戻して 3 分、確かめ 6 回（1 回は systemctl 30 秒、kubectl 30 秒、etcd のメンバー一覧とローカルの `/health` と各メンバーの Status、各 5 秒、メンバー 9 まで）。これに mamelet が許可を受け取るまでの 10 分を足す。遅いが正常な版上げが「結果不明」で終わらない。許可の期限も、その分と猶予だけ延びる（承認の期限は越えない）。

空きの容量とスナップショットの場所は、k3s と同じく、unit の引数（`--etcd-snapshot-dir`、`--data-dir`・`-d`）、`config.yaml.d/*.yaml`・`*.yml`（名前の順に、後が勝つ）、`config.yaml` の順に決める。`data-dir` が既定（`/var/lib/rancher/k3s`）でなければ、また読めない値なら、版上げを断る。

k3s の再起動は Pod を止めない（install スクリプトの unit は `KillMode=process` で、containerd とコンテナは動き続ける）。そのため既定では cordon も drain もしない。plan の diff は、何が再起動し（kubelet、server では API server と etcd のメンバー、残る etcd のメンバー数）、何が変わらないかを言う。

### 5. 安全の約束（不変条件）

- `NodeK3sExisting` は token を作らず、読まず、書かない。config.yaml と unit を書かない。起動引数を足さない。入れ直さない。ノードを cordon・drain・削除しない（`remove-k3s-node` はこの kind にない）。server には別の [`NodeK3sManifest`](../graph-schema.md#nodek3smanifest) でマニフェストを宣言できる（ADR 0023）。既存の `write-k3s-manifest` の承認だけを使い、k3s 本体や設定には触れない。
- 書くのは `/usr/local/bin/k3s`、`/usr/local/bin/k3s.mamela-previous`、mamelet の状態ディレクトリの記録だけ。実行するのは `systemctl show`・`systemctl restart <unit>`、`k3s --version`、`k3s kubectl get`、`k3s etcd-snapshot save` だけ。
- 1 回の plan で、1 つのクラスタのメンバーを高々 1 台しか上げない。server は全員が健全で etcd が完全なときだけ。k3s の再起動（版上げと戻し）は、server ではいつも、直前にほかの etcd のメンバーが全員 healthy なときだけ。
- 失敗は、人が見るまで次へ進まない。
- メンバーのマシンの再起動（プロバイダーの変更）も、クラスタの中で 1 台ずつ、健全なあいだだけ（agent が先、server が最後。それぞれ版上げと同じ順）。k3s の版上げと同じ plan には入らず、版上げの記録があるあいだは待つ。
- 宣言から外しても、何も変えない。
- メンバーのノードで、k3s（`k3s`、`k3s-agent`）を起動・停止・再起動・reload する宣言（`NodeService`、`NodeFile`・`NodeArtifact` の `restart`・`reload`）は、宣言の時点で拒否する（MAM-GRAPH-0110）。それらは版上げの順番と健全さの確認を通らずに k3s を再起動し、1 回の apply で server を全部再起動しうる。k3s の設定の変更は、人が 1 台ずつ行う。どの kind がどの service に触れうるかは、kind が汎用の `KindDef.Services` で言う。

## 結果

- 手で作った HA クラスタを、作り直さずに Mamela の宣言に載せ、まず observe-only で観測を確かめ（plan は変更を示して拒否する）、外したあと 1 台ずつ上げられる。
- `NodeK3s` のクラスタ、その通信、golden は変わらない。node provider のマニフェストの digest は変わる（新しい kind）ので、この版の前に作った plan の承認は使えない。

## まだないもの

- **cordon・drain の宣言（既定は off）:** agent には admin の kubeconfig がなく、server から行う必要がある。今は、再起動で Pod が止まらないことに頼る。
- **arm64 の sha256:** 宣言の sha256 は 1 つ（linux/amd64）で、`NodeK3s` と同じ制限。
- **Kubernetes のノード名がマシンの名前と違うクラスタ:** 今は止まる（MAM-PLAN-0206）。
- **join URL を環境ファイル（`K3S_URL`）だけに持つ agent:** 環境ファイルを読まないので止まる。
- **実機での確認:** mamelet 0.12.0 は、etcd のクライアントポート（`https://127.0.0.1:2379`）に HTTP の gateway として聞いていた。k3s v1.33.6+k3s1 の HA クラスタで、そのポートは gRPC だけを話し、いつも読めなかった（`Post https://127.0.0.1:2379/v3/cluster/member/list: EOF`。安全な側だが、server は 1 台も上げられない）。0.12.1 の読み方（3 の「etcd の読み方」）の各部（2382 の一覧と `/health`、2381・2382 が loopback だけであること、2379 が gRPC だけであること）は、そのクラスタで読み取りだけで確かめたが、gRPC の Status の呼び出しは、偽物のサーバー（HTTP/2、gRPC の枠、trailer）でしか試していない。読めなければ plan は待つ（安全な側）。
- **etcd の読み方の前提:** k3s が gateway を `127.0.0.1:2382` に開くこと（k3s の既定。`etcd-arg` で変えたクラスタは読まない）、メンバーのクライアント URL の証明書が etcd の CA で、その URL のアドレスに有効なこと、Status の `leader` と `errors` が etcd の意味どおりであること（etcd は leader のないメンバーの `errors` に no leader を入れる）。Status は、そのメンバーが**信じている** leader を言う。分断されたメンバーは、選挙の時間切れまで古い leader を言いうる。全メンバーが同じ leader を言うこと、ローカルの `/health`（linearizable な読み取り）、再起動の直前にもう一度読むことで補うが、quorum の完全な証明ではない。
- **gRPC の最小の実装:** etcd のクライアント（`go.etcd.io/etcd/client/v3`）と gRPC のライブラリに依存せず、Status の 1 つの呼び出しだけを `net/http` の HTTP/2 で書いた。etcd の proto の番号（`StatusResponse` の 1・4・8・10、`ResponseHeader` の 2）が変われば読めなくなる（読めなければ healthy でない。安全な側）。
- **失敗の記録を消す操作:** 今はノードで人がファイルを消す。`mamela act` の明示操作にできる。
- **スナップショットの片付け:** `mamela-pre-upgrade-*` は k3s の保持の設定に任せる。
- **時間:** apply は版上げ 1 台に最大約 53 分かかる。mamelacd の apply もその間待つ。
- **etcd のメンバー名:** k3s の名づけ（`<ノード名>-<16 進 8 桁>`）に頼る。違う名づけのクラスタでは、plan が MAM-PLAN-0206 で止まる（安全な側）。
- **環境ファイルの設定:** unit の環境ファイル（token を含みうる）は読まないので、そこにある `K3S_DATA_DIR`・`K3S_ETCD_SNAPSHOT_DIR` は見えない。config.yaml と config.yaml.d は、スナップショットの場所と data-dir だけを読む。

## 追記: CLI のリンク（kubectl・crictl・ctr。2026-12-11）

### 文脈

upstream の install スクリプトは、`/usr/local/bin` に `kubectl`・`crictl`・`ctr` を `k3s` へのシンボリックリンクとして作る（`ln -sf k3s /usr/local/bin/<名前>`。`INSTALL_K3S_SYMLINK=skip` なら作らない。既定では、そのパスに何かあれば〔`-e` はリンクをたどるので、行き先のないリンクは「ない」〕、または同じコマンドが PATH のほかの所にあれば作らない。`force` なら上書きする）。

ところが、別の道具（Ansible の role など）で入れたクラスタでは、これらが版つきの写し（`/usr/local/bin/k3s-v1.33.6+k3s1`、通常のファイル）へのリンクになっていることがある。Mamela が `/usr/local/bin/k3s` を上げても、`kubectl` などは古い版のままになる。運用者は、これを Mamela に任せたい。

### 決定

1. **宣言は opt-in で、別の kind にする。** `NodeK3sExistingLinks`（名前 `<node>/k3s-links`、spec は `node`・`cluster`・`links`。`links` は `crictl`・`ctr`・`kubectl` のうち 1〜3 個、重複なし、正規形では名前の順）。K3s の Pome 0.2.2 の `K3s.existing_links(nodes, cluster, K3s.cli_links())`（信用しない運用者は `K3s.existing_links_on(ext, cluster, links)`）で、クラスタの全メンバーに宣言する。同じ宣言のそのノードに、同じクラスタの `NodeK3sExisting` がなければ拒否する（MAM-GRAPH-0110）。
   - `K3s.Existing` は pub な record なので、フィールドを足すと、それを作るすべての宣言が壊れる。`existing` に引数を足しても同じである。別の関数なら、今の宣言は何も変わらない（追加なので patch。0.2.1 から 0.2.2）。
   - `NodeK3sExisting` の spec にフィールドを足す案もあった。足さない宣言の正規形は変わらないが、別の kind にすると、(a) 宣言から外すのが行 1 つで済み、(b) plan の状態（版上げを待つ・拒否・change）と健康を版上げと別に示せ、(c) 版上げの plan と golden に触れない。名前は `links` を自分で選べる（`/usr/bin/kubectl` を使い続けたいノードは `kubectl` を外す）。
   - リンクの名前は 3 つに限る。Mamela は `/usr/local/bin` の決まった 3 つのパスにしか書かない。
2. **観測（mamelet 0.12.2、読み取りだけ）。** revision の部分の `member.links` が挙げるリンクだけを見る。各パスを `lstat` で（リンクをたどらずに）読み、ない（`absent`。そのときは PATH のほかの所〔`/usr/local/sbin`・`/usr/sbin`・`/usr/bin`・`/sbin`・`/bin`・`/snap/bin`〕に同じコマンドがあるか）、シンボリックリンク（書いてあるとおりの行き先。`[A-Za-z0-9._+@/-]` で 255 字までで、アドレスを含まないものだけを報告し、ほかは「報告しない行き先」とする）、通常のファイル（sha256）、ディレクトリ、その他、のどれかを報告する。あわせて `/usr/local/bin` の版つきの写し（`k3s-v<版>` の通常のファイル、16 個まで）を「残っているもの」として報告する。plan はこれを MAM-PLAN-0127 の facts に示す。宣言しないノードの報告には何も足さない。
3. **変更（`k3s.links-existing`、MAM-POL-0217）。** 宣言したリンクのうち、ないもの・`k3s` 以外を指すリンクを `k3s` に向ける（行き先は install スクリプトと同じ相対の `k3s`。`k3s` と `/usr/local/bin/k3s` のどちらを指していても同期しているとみなす）。
   - **承認が要る**（ApprovalRequired）。何も再起動しないが、ノードの上の人やスクリプトが使う `kubectl` の版が変わる（今は v1.33.6 のものを v1.33.13 にする）ので、自動にはしない。削除を含まないので、`sync = "push"` の push でも承認されうる。observe-only・保護のノードでは拒否し（MAM-POL-0312）、許可を出さない（`Protect` が `relink` を外す）。
   - **拒否するもの（MAM-PLAN-0233、Blocked）:** 宣言したリンクのどれかのパスに、通常のファイル・ディレクトリ・その他・報告しない行き先のリンクがある、または、ないが同じコマンドが PATH のほかの所にある（作ると、それを隠す。install スクリプトと同じく作らない）。そのメンバーのリンクは 1 つも変えない。人が動かす（または宣言から外す）。
   - **版上げとは同じ plan に入らない。** メンバーが宣言の版で動いていて（`NodeK3sExisting` が in sync になる条件）、宣言と違う所がなく、版上げの途中の記録がないときだけ計画する。そうでなければ待つ（MAM-PLAN-0128）。失敗の記録（MAM-PLAN-0207）は、リンクを止めない（リンクは何も再起動しない）。etcd の健全さも見ない。
   - **mamelet は、許可の前提を確かめてから変える。** 許可は、各リンクについて plan が見たもの（ない、または同じ行き先のリンク）を持つ。mamelet は、どれか 1 つでも今そうでなければ、何も変えずに断る（Refused。すでに `k3s` を指すものは済みとして飛ばす）。`/usr/local/bin/k3s` が通常のファイルでなくても断る。版上げの途中（記録が upgrading）、observe-only・保護でも断る。
   - **作り方:** ないパスには `symlink(2)` で直接作る（何かあれば失敗し、何も置き換えない）。リンクを向け直すときは、同じディレクトリに新しいリンク（`.<名前>.mamela-new`）を作り、rename の直前にもう一度パスが plan の見たリンクのままかを確かめ、rename で置き換える（パスがなくなる瞬間がない）。前の回の新しいリンクが残っていれば（シンボリックリンクなら）置き換え、通常のファイルなら触らずに失敗にする。書くのは `/usr/local/bin` の、宣言した名前とその新しいリンクだけである。
   - **消さない:** リンクが指していた写し（`k3s-v1.33.6+k3s1`）は消さない。plan の diff の `keeps` と facts が「残っている」と言う。人が、使うものがないと確かめてから消す。
   - **再起動しない:** k3s と unit に触れない。
4. **健康（ADR 0020）。** `NodeK3sExistingLinks` の健康は、宣言したリンクが全部 `k3s` を指せば ok、そうでなければ degraded（MAM-HEALTH-1008）。unhealthy にはしない（k3s 自体は動いている）。報告がない・古いときは unknown。
5. **互換。** mamelet 0.12.2 は、報告で拡張 `k3s-existing` の版を 2 と言う。Control Plane が書く部分の版は 1 のままで、`links`・`relink` は版 2 を言う mamelet のノードの部分にだけ入れる（入れると 0.12.1 は部分ごと断るため）。リンクを宣言しないノードは 0.12.1 のままでよい。0.12.1 のノードにリンクを宣言すると、そのリンクの plan だけが MAM-PLAN-0122 で止まり、版上げはそのまま進む。node provider のマニフェストの digest は変わる（新しい kind と操作）ので、この版の前に作った plan の承認は使えない。

### 結果

- 5 の「書くのは `/usr/local/bin/k3s`…だけ」に、宣言したときだけ `/usr/local/bin/{kubectl,crictl,ctr}`（とその新しいリンク）が加わる。それ以外の約束は変わらない。
- 宣言しないクラスタの graph・plan・部分・報告は変わらない（テストで確かめる）。

### まだないもの

- install スクリプトの `force` に当たるもの（通常のファイルを置き換える）は作らない。人が動かす。
- `/usr/local/bin` 以外の `BIN_DIR`（`INSTALL_K3S_BIN_DIR`、`/opt/bin`）のクラスタは扱わない（版上げも `/usr/local/bin/k3s` だけを扱う）。
- 残っている写しを消す明示操作（`mamela act`）はない。

## 代わりに考えたもの

- **`NodeK3s` に「引き継ぐ」フラグを足す:** 種類・通信・golden を共有すると、Mamela の作るクラスタの約束（unit と token を書く）と、既存のクラスタの約束（書かない）が 1 つの kind に混ざる。分けた。
- **system-upgrade-controller にクラスタの中から上げさせる:** [k3s の運用](../design/k3s-operations.md)と同じ理由で採らない（バイナリの持ち主が 2 つになる）。ただし、このクラスタでは ArgoCD がクラスタの中を持つので、Mamela はクラスタの中に何も置かない。
- **クラスタを 1 つのリソースにする:** 承認と許可はノードごと（mamelet ごと）なので、メンバーごとのリソースにし、クラスタの条件は plan が同じクラスタのメンバーをまとめて見る。
