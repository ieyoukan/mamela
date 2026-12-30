# 宣言のリポジトリで運用する（mamelacd、ADR 0010・0012）

宣言を GitHub のリポジトリに置き、PR で plan を読み、コメントで承認し、マージで反映する。設計は [ADR 0010](adr/0010-gitops-from-the-control-plane.md) と [ADR 0012](adr/0012-mamelacd.md)。

Control Plane のホストで、次の二つが動く。

- **mamelacd:** GitHub を見に行く。GitHub のトークンと自分の DB だけを持つ。
- **`mamela api`:** 本体の局所 API（Unix ソケット）。mamelacd に頼まれた plan・承認・apply を、CLI と同じ処理で行う。

GitHub や CI から Control Plane へ入る道は要らない。資格情報と状態は本体から動かず、mamelacd からも読めない。

## 用意

1. **宣言のリポジトリ:** 宣言の Pome を置く。非公開を勧める（宣言にはサイトの値が入る）。依存の Pome は、Control Plane のホストの Pome のキャッシュにあるもの、または `[replace]` でホストの絶対パスを指したものにする（評価は何も取りに行かない）。
2. **プログラム:** linux/amd64 の `mamela` と `mamelacd` を `/usr/local/bin` に置く（`GOOS=linux GOARCH=amd64 go build -o dist/ ./cmd/mamela ./cmd/mamelacd`）。
3. **unit とユーザー:** 次のものを入れる。
   - `mamela-api.service`（ユーザー `mamela-cp`）
   - `mamelacd.service`（ユーザー `mamelacd`）
   - グループ `mamela-api`（ソケットに届くのはこのグループだけ）

   Control Plane の単体インストールには GitOps のサービスを含めない。別途 `mamelacd units --out units` で unit と `install-gitops.sh` を書き、ホストで読んでから root で実行する。unit は `/etc/mamela/site.toml`、`/etc/mamela/providers.toml`、`/var/lib/mamela/state.db` を見る。ホストが別の場所に置いているなら、unit を直す。
4. **GitHub のトークン:** そのリポジトリだけの fine-grained token を作る。権限は次のものだけにする。
   - Contents: read
   - Pull requests: read and write
   - Commit statuses: read and write（deploy の `mamela/<dir>`、健康の `mamela/health: <dir>`、capability の `mamela/capabilities: <dir>`）

   `sync = "push"` で PR を使わない（main に直接 push する）なら、設定に `pull_requests = false` を書く。mamelacd は PR を一切読まず（PR の一覧、コメント、マージ元の PR の検索をしない）、トークンには Pull requests の権限が要らない（Contents: read と Commit statuses: read and write だけ）。PR を開いても plan のコメントは付かず、コメントでの承認もない。マージされた先頭は、そのコミットの作者が `authors` にいれば push として扱う。`sync = "push"` でないと承認する手段がなくなるので、`pull_requests = false` だけを書いた設定は読み込みで拒否する。

   PR のない先頭（`sync = "push"` の直接の push）の評価失敗や停止の理由は、commit status の description に出る。それに加えてコミットへのコメントも付けたいときは Contents: write が要る（任意）。ただし Contents: write は、そのトークンでブランチへ書けることでもある（`mamelacd` が乗っ取られたときの範囲が広がる）ので、勧めない。権限がなければ、`MAM-GIT-0002` を 1 度だけログに出し、コメントは付けない（理由は status とログにある）。

   `/etc/mamelacd/github-token` に置く（所有者 `mamelacd`、0600）。
5. **設定:** `/etc/mamelacd/mamelacd.toml` に書く（所有者 `root`、グループ `mamelacd`、0640）。

   ```toml
   repo = "you/infra"              # 宣言のリポジトリ
   branch = "main"                 # この先頭の宣言を反映する
   dirs = ["lab/k3s", "lab/web"]   # 宣言（Pome のディレクトリ）。省くと Control Plane の site から取る（下）
   token_file = "/etc/mamelacd/github-token"
   # api_url = "https://api.github.com"   # GitHub Enterprise など、別の API のとき
# sync = "push"                 # PR なしで、main への push を承認として同期する（下の「push で同期する」）
   authors = ["you"]               # この人たちの PR だけを plan する（fork の PR は扱わない）
   approvers = ["you"]             # 承認できる人
   # self_approval = false         # 作者が自分の PR を承認できないようにする
   approval_ttl = "24h"            # 承認の期限（7 日まで）
   # resync = "10m"                # 収束済みの宣言を plan し直して、ずれを探す間隔（既定 10m、"0" で止める）
   # active_interval = "10s"       # 何かが進んでいるあいだ（待ちがある宣言）の poll の間隔（既定 10s、5s 以上、interval 以下）
   # retry = "5m"                  # apply が失敗したあと、同じ先頭をやり直すまでの間隔（既定 5m、"0" でやり直さない）。評価器が一時的に使えないときの再評価の間隔にも使う
   # retry_max = 3                 # やり直す回数の上限（既定 3、0 から 20）。同じ変更が戻ってくる（stale、または apply して plan がまだ同じ）回数の上限にも使う（retry_max + 1 回で止まる）
   # self_heal = true              # sync = "push" のとき、ずれを戻す plan を作者の名前で承認する
   # pull_requests = false        # sync = "push" で PR を使わないとき。PR を読まない（トークンに Pull requests の権限が要らない）
   # health_status = "state"     # GitHub の健康表示を状態のみに制限（既定 "summary"）
   # health_interval = "10m"      # 各宣言の健康を見る間隔（既定 10m、1m 以上、"0" で見ない）。apply の後にもすぐ見る（下の「健康を見続ける」）
   # notify_webhook_file = "/etc/mamelacd/webhook-url"   # 健康の変わり目を POST する webhook の URL を置いたファイル（秘密。所有者 mamelacd、0600）
   # notify_settle = "30m"        # 新しい健康の状態がこれだけ続いてから通知する（既定 30m、"0" ですぐ、24h まで）。unhealthy は待たない
   # capability_expansion = "host" # sync = "push" のとき、capability が増えた plan を push では承認しない（既定 "push"。下の「宣言ができることの変化」）
   interval = "1m"                 # GitHub を読む間隔
   mamela_socket = "/run/mamela/api.sock"
   state_db = "/var/lib/mamelacd/state.db"
   ```

   - **`dirs` を省く:** site（`mamela.site.toml`）の `[[declaration]]` に `dir = "lab/k3s"` を書いておくと、mamelacd は poll のたびに `mamela api`（`GET /v1/stacks`）から一覧を取る。`dir` のない宣言は同期しない。取れなければ前の一覧を使い続け、起動時に取れなければ起動しない。`[[declaration]]` を書くと、一覧にないスタックはすべて拒否される（[宣言の必須条件](declaration-requirements.md#control-plane-の独立した検査)）。
   - **設定を変えたら:** `systemctl kill -s HUP mamelacd` で `mamelacd.toml` とトークンを読み直す。誤りがあれば今の設定のまま動き、理由をログに出す。`repo`・`mamela_socket`・`state_db` を変えたときだけ、再起動が要る。
6. **ツールチェーン:** `/etc/mamela/api.env` で指す（例: `MAMELA_TOOLCHAIN_DIR=/var/lib/mamela/src/.tools/bin`、`EMELA_POME_CACHE=/var/lib/mamela/src/.tools/pomes`）。評価するのは `mamela api` なので、mamelacd には要らない。
7. **起動:** `systemctl enable --now mamela-api mamelacd`。mamelacd は `mamelacd.toml` がなければ起動しない。起動時に API の版を確かめ、違えば止まる（`mamela` と `mamelacd` は同じ版にそろえる）。

## 使い方

1. ブランチで宣言を変え、PR を開く。
   - mamelacd が plan を PR にコメントする。変更・理由・送る要求をすべて書き、digest を付ける。
   - commit status `mamela/<dir>` も付ける。
   - push するたびに plan し直す。
2. 承認者が、コメントにある 1 行を PR に書く。

   ```
   /mamela approve sha256:...
   ```

   mamelacd がその PR に出した plan で、digest が完全に同じものだけが承認される。
3. PR をマージする。mamelacd は、ブランチの先頭の宣言を見る。
   - 先頭の宣言が承認した plan と同じなら、apply する。guard は前後に走る。
   - 違えば（main が先に進んでいたときなど）、先頭を plan してマージした PR にコメントする。その承認があれば、すぐに apply する。
   - 先頭でなくなった古いマージは、承認されていても apply しない（後のマージを戻さないため）。
4. 結果は PR のコメントと、先頭のコミットの commit status に出る。
   - apply の後は先頭を plan し直す。次の段階に変更があれば、新しい digest の承認を待つ。
   - 待ち・拒否のあいだは poll のたびに plan し直す（同じ状態は二度コメントしない）。

## 配布物の版を変える（`mamela.sum` と `mamela pin`）

宣言が sha256 を書かずに取得先の URL だけを書くもの（`Mamela.artifact_pinned`、`key_sha256` が `""` の `Mamela.AptRepo`、K3s の Pome の `server_pinned`・`agent_pinned`）は、sha256 を宣言の Pome のルートの `mamela.sum` から取る（[graph-schema.md の「配布物の sha256 と mamela.sum」](graph-schema.md#配布物の-sha256-と-mamelasum)）。Control Plane の評価は何も取得せず、`mamela.sum` も書かない。`mamela.sum` は、mamelacd が送る宣言のツリー（GitHub の tarball）にそのまま入る。

版を上げるときは、手元で次のようにする。

1. 宣言の版（URL を作る値。k3s の版 `"v1.37.3+k3s1"`、node_exporter の `v`）を書き換える。URL が変わる。
2. `mamela pin <pome-dir>` を実行する。`mamela.sum` にない URL の sha256 を書き、使われなくなった行を消す。GitHub のリリースの asset は、GitHub が示す digest とリリースのチェックサムファイルが一致すれば、asset を取得せずにその値を書く（k3s のように大きなバイナリでも数秒で終わる）。それ以外は取得し（https だけ、512 MiB まで）、リリースの asset ならあるほうと照合する。食い違えば何も書かない。足した行と消した行を表示する。
3. 表示と `git diff mamela.sum` を確かめる。署名鍵（APT の `keyUrl`）を新しく固定したときは、`mamela pin` の案内に従って、鍵の指紋を配布元が公開しているものと照合する（`mamela pin` が保証するのは、初めて取得したときのバイト列だけ。TOFU）。
4. 宣言と `mamela.sum` を **同じコミット** にして PR を出す。mamelacd が plan をコメントする。

- **忘れたとき:** `mamela.sum` にない URL があると、評価が `MAM-EVAL-0601` で止まり、PR のコメントにその URL と `mamela pin <declaration>` が出る。何も apply されない。古い sha256 が残ったまま通ることはない（版を変えれば URL が変わる）。
- **CI で確かめる:** `mamela pin --check <pome-dir>` は、ネットワークを使わず、足りない行（あれば終了コード 1）と使われていない行を示す。何も書かない。
- **取得し直して確かめる:** `mamela pin --verify <pome-dir>` は、`mamela.sum` のすべての URL を取得し直して照合する（何も書かない）。公開済みのファイルが変わっていれば `MAM-PIN-0302`。
- **手で直さない:** `mamela.sum` は道具のファイルで、形が違えば（重複、順序、コメント、未知の行）評価が `MAM-EVAL-0602` で止まる。git から戻すか、消して `mamela pin` で書き直す。

<a id="reading-alerts"></a>
## 通知を受け取ったら

| 見るもの | 分かること |
|---|---|
| `mamela/capabilities: <dir>` | 宣言で可能な操作や必要になり得る権限の差分。success は比較結果の通知に使う。 |
| `mamela/<dir>` | 同期状況や承認待ち。実行した操作は Control Plane の計画と操作記録でも確認する。 |
| `mamela/health: <dir>` | 観測した健康状態。共有基盤の警告で、同期済みの複数の宣言が同時に degraded になることがある。unknown では対象の健全性を確認できない。 |

ホスト上で mamelacd の実行ユーザーとして、設定ファイルと対象ディレクトリを指定する。次は架空の例。

```sh
mamelacd status --config /etc/mamelacd/mamelacd.toml
mamelacd caps --config /etc/mamelacd/mamelacd.toml --dir prod/web
```

`mamelacd caps` はローカルの SQLite を読み取り専用で開く。GitHub、Control Plane、Emela や古い Pome のキャッシュに接続する必要はない。現在の先頭が参照する保存済み plan と現在の基準を比較し、追加行と削除行をすべて出す。比較不能なら `MAM-GIT-0705` で止まる。同じ revision の plan を使い回すと、先頭と plan のコミットが異なる場合がある。古い通知を調べるときは両端の SHA を確認し、基準が進んでいたらログか当時の checkout での `mamela check --diff` を使う。

- `permission +2/-1` は権限を表す行の増減。操作や対象パスの変更でも両方に数える。実際の付与範囲はプロバイダー側の ACL と guard で照合する。`operation` のマイナスは可能な操作の一覧から外れたことを表す。削除や停止の実行記録は操作履歴で確認する。`order` は更新順序などの制約。
- 初回の同期済み状態を基準にできる。基準よりできることが増えたときは、差分のない plan で同期済みになっても基準を進めない。次の通知に同じ行が含まれる場合がある。各通知の数字は合算しない。
- 通知の plan 状態は評価時点のもの。再送の間に状況が変わる場合がある。変更日時、対象、影響と最新の plan を確認する。通知を消すために承認したり、DB を書き換えたりしない。

## 宣言ができることの変化（`mamela.caps`、`capability_expansion`、ADR 0021）

宣言ができること（capability: 宣言する資源、至りうる操作、プロバイダーの権限とその場所、mamelet に許す動作とその条件、拡張が守る順番）は、Control Plane が評価したツリーから計算する。`mamela caps <pome-dir>` が同じものを出す。

- **lock（任意、勧める）:** `mamela caps --write <pome-dir>` で宣言の Pome のルートに `mamela.caps` を書き、宣言と一緒にコミットする。`mamela plan` と局所 API の plan は、宣言が `mamela.caps` にないことをできるなら `MAM-CAPS-0101` で断る（何も plan しない。PR のコメントと status に理由が出る）。できることを増やす変更は、`mamela caps --write` で書き直したファイルをコミットに含める。レビューでは `git diff mamela.caps` が「このコミットで宣言が新しくできること」になる。CI では `mamela caps --check <pome-dir>`（ちょうど同じでなければ終了コード 1）。
- **差分を見る:** `mamela check --diff <base> <pome-dir>`。base は git のリビジョン（`origin/main` など）か、元の宣言のディレクトリ。足されたものに `+`、消えたものに `-`（`--json` は `mamela-caps-diff/v1`）。オフラインで決定的。
- **commit status:** mamelacd は、宣言ごとに最後に apply した先頭（in sync で、できることが増えていない先頭も）の capability を基準として覚え、先頭が基準と違えば、`mamela/capabilities: <dir>` を付ける（いつも success。知らせるだけ）。description は `+4 k3s.links-existing (k3s-server-1..) since <sha>` のような要約、同じなら `unchanged since <sha>`。ログに 1 度（`MAM-GIT-0701`）。PR の plan のコメントにも差分を書く。
- **通知:** 増えたときは、`notify_webhook_file` の webhook に POST する（`event: "capabilities"`、`content`・`text`、`repo`・`dir`・`commit`・`base`・`summary`・`added`・`removed`）。失敗は 1 分おきに 5 回まで送り直す（`MAM-GIT-0704`）。
- **`capability_expansion = "host"`（任意、`sync = "push"` のときだけ）:** 基準より capability が増えた plan を、push では承認しない（`MAM-GIT-0702`）。commit status が `mamela approve <digest>` を言う。ホストで差分を読んで承認すれば、次の poll で apply し、それが新しい基準になる。基準がまだないとき（最初の先頭）と、API が capability を返さないとき（古い mamela、`MAM-GIT-0703`）も、増えたとみなす。既定の `"push"` は今までどおり（知らせるだけ）。

capability は Control Plane が計算する。リポジトリの `mamela.caps` は上限の申告で、その中身を信じて何かを許すことはない。

## push で同期する（`sync = "push"`、ADR 0014）

書く人が一人なら、PR もコメントも要らない。`mamelacd.toml` に `sync = "push"` を書くと、`main` の先頭のコミットの作者が `authors` にいれば、その先頭を plan し、変更があれば作者の名前で承認して、次の poll で apply する。結果は commit status（`mamela/<dir>`）に出る。

- **削除は承認しない:** 削除を含む plan は、status に `mamela approve <digest>` が出る。digest を付けずに `mamela approve` を実行すると、承認待ちの一覧から中身を見て選べる。Control Plane のホストで承認すると、次の poll で apply する。
- **k3s のマニフェストも承認しない:** k3s が cluster-admin で適用するので、`NodeK3sManifest` の書き込みを含む plan も、削除と同じくホストで承認する。
- **ブランチ保護:** PR 必須の保護は外す（force push と削除の禁止は残す）。ブランチへ書ける人が、承認する人になる。複数人で運用するなら `sync = "approval"`（既定）にする。
- **approvers は空でよい:** push では承認のコメントを読まない（PR の承認コメントは、これまでどおり動く）。

## 観測だけの名前（observe-only）

Control Plane の policy の `observeOnly`（site の `observe_only`）にある名前の変更は、plan に出るが拒否される（MAM-POL-0312。[architecture.md](architecture.md) の「観測だけ」）。mamelacd は、これを失敗とも、承認するものとも扱わない。

- **commit status:** ほかに変更がなければ success で、`N held by observe-only (MAM-POL-0312): shown, not applied` と出る。ほかの変更や待ちがあれば、その説明に `; N held by observe-only` を足す。
- **PR のコメント:** 止めた変更の数と、外し方（Control Plane のホストで `observeOnly`・`observe_only` から名前を外す）を書く。承認の 1 行は、ほかに変更があるときだけ出る。
- **push:** ほかに変更があれば、push はその plan を承認する。止めた変更は apply でも実行されない（`held: observe-only`）。
- **繰り返さない:** 止めた変更だけの先頭は `held` の状態になり、poll のたびには plan し直さない。`resync` の間隔ごとに plan し直し、同じなら何も言わない。
- **外したとき:** 次の `resync` の plan に、変更として出る。ずれと同じく、push では承認しない（`self_heal` がなければ、ホストで `mamela approve`）。すぐに進めたいときは、ホストで plan して承認する。

## ずれを見つける（`resync`、`self_heal`）

収束済みの先頭は、新しいコミットがない限り plan し直さない。それだけだと、あとから世界が変わっても（サービスを手で止めた、バイナリを替えた、VM が落ちた）、commit status は「in sync」のままになる。`resync`（既定 10 分）ごとに、収束済みの宣言を plan し直す。plan は観測するだけで、何も変えない。

- **ずれがあれば:** commit status に変更の数が出て、ログに `drifted` と出る。そのずれを戻す plan は、`mamela approve <digest>`（ホスト）で承認する。
- **`self_heal = true`（`sync = "push"` のとき）:** ずれを戻す plan を、先頭の作者の名前で承認して、次の poll で apply する。削除を含む plan と、blocked の plan は承認しない（ホストの承認が要る）。
- **`self_heal = false`（既定）:** ずれを戻す plan は push では承認しない。これは、ずれを見つけた直後だけでなく、そのあとの waiting・blocked・plan できなかった・失敗の状態を経ても、戻し終わる（in sync になる）まで変わらない。ホストの `mamela approve` で承認した戻しの、次の段も同じである。新しいコミットで始まる変更の段は、これまでどおり push が承認する。
- 宣言のとおりに戻すだけで、宣言にないものは消さない。

## 速さ（段をつなげる、待ちを短くする、やり直す）

1 つの変更は、いくつかの段（VM、k3s の導入、サービスの起動、版上げの 1 台ごと）に分かれ、段ごとに plan、承認、apply がある。待つのは、承認の人（人の承認が要るとき）と、世界の変化（VM の起動、mamelet の報告）だけにする。

- **段をつなげる（`sync = "push"`）:** 1 回の poll の中で、plan → push による承認 → apply → 次の段の plan → … と続ける（1 宣言につき 1 回の poll で最大 12 段）。次の poll を待たない。削除を含む plan、blocked の plan、ずれ（`self_heal` なし）の plan は承認しないので、そこで止まる。
- **待ちがあるときは短く poll する（`active_interval`）:** 宣言が「依存するものを待っている」（`waiting`、plan できなかった）あいだ、または段が 12 を超えて続くあいだは、次の poll を `active_interval`（既定 10 秒）で行う。何もないときは `interval`（既定 1 分）。
- **GitHub への読み取りは少ない:** 何も変わっていない poll で、承認方式は 3 リクエスト（open と closed の PR の一覧、ブランチの先頭）、`sync = "push"` は 4 リクエスト（先頭のコミットの作者を足す）である（PR が closed の信頼 PR 30 件のときの実測は、33 から 3 になった）。PR のコメントは、その PR の `updated_at` が、前にコメントを読んだときと変わったときだけ読む（`updated_at` は PR へのコメントでも動く）。`active_interval` の 10 秒で回り続けても、1 時間に 1,500 前後で、GitHub の 5,000 の枠に収まる。open の PR は全件（100 件ずつ、10 ページまで）、コメントは全件（100 件ずつ、50 ページまで）を読む。
- **GitHub のレート制限:** 403 または 429 で、Retry-After か X-RateLimit-Reset があれば、その時刻まで GitHub に何も送らず、1 行（`MAM-GIT-0003`、いつ再開するか）をログに出す。poll の間隔はその時刻まで延びる。残りが 0 と分かった時点（`X-RateLimit-Remaining: 0`）でも、次の要求は送らない。待っているあいだも何も失われない。`mamelacd status` の `next` に、延びた予定が出る。
- **失敗はやり直す（`retry`、`retry_max`）:** apply が失敗すると、`retry`（既定 5 分）あとに、同じ先頭を plan し直し、承認（`sync = "push"` ならその push）して apply する。最大 `retry_max` 回（既定 3）。apply は世界を見直して続きから進むので、繰り返してよい。commit status に `(retry 1/3 in 5m0s)`、上限を超えると `(gave up after 4 tries)` と出る。新しいコミットは数え直す。`sync = "approval"` では、やり直しの plan にも承認のコメントが要る。
- **同じ変更が戻ってくるときは止まる（`MAM-GIT-0101`）:** `sync = "push"` が承認した plan の apply が stale（世界が plan の前提と違った）で終わり続ける、または apply したのに同じ変更の plan がまた出る、という繰り返しが `retry_max + 1` 回続くと、それ以上自動では承認しない。commit status、ログ、コメント（マージ元の PR があればそこ、なければコミット）に、何が・なぜ・どうするかを出す。1 時間より間が空いた apply は、繰り返しに数えない（ときどきの修復は止めない）。新しいコミットを push するか、ホストで `mamela approve <digest>` する（それは次の poll で apply される）と動く。`sync = "approval"` では人が承認するので、この上限はない。
- **評価器が一時的に使えないとき（`MAM-GIT-0201`）:** API が評価を断った理由が、ツールチェーンの差し替え中（`MAM-EVAL-0001`）、ビルドの時間切れ（`MAM-EVAL-0102`）、ディスクが満杯のときは、宣言のせいではないので、その先頭は `retry` の間隔（`retry = "0"` なら `interval`）で評価し直す。commit status は `not evaluated for now (...): trying again in 5m0s` と出る（`pending`）。評価は何も変えないので、回数の上限はない（ログと `mamelacd status` に出続ける）。それ以外の理由（ビルドの失敗、宣言の `fail` など）は宣言の誤りで、新しいコミットが来るまで評価し直さない。理由は commit status の description、ログ、コメントに出る（`sync = "push"` の先頭は PR がないので、コミットへのコメント）。

mamelet は、次の poll を待たずに、自分の revision が新しくなった（承認した操作が許可された）ときに、すぐ動く。Control Plane の `GET /v1/nodes/<node>/wait?after=<serial>&seconds=<n>` が、新しい revision が出るか、最大 30 秒で返る。古い Control Plane は、このリクエストを知らない（404）ので、mamelet は今までどおり `intervalSeconds`（既定 30 秒）ごとに動く。

## 動いているか見る（`mamelacd status`、ログ、トークンの入れ替え）

mamelacd は、正常に待っているあいだは何も出さない。それがハングと区別できるように、次のものを持つ。

- **heartbeat:** poll のたびに、始まりと終わり（時刻、結果、所要時間、次の予定）を `state.db` に記録する。
- **`mamelacd status --config /etc/mamelacd/mamelacd.toml`:** それを読んで、最後の poll、次の poll、プロセス（pid、版、稼働時間）、各 dir の head の状態と意味、固定したアカウントを表示する。`mamelacd` のユーザーで実行する（`sudo -u mamelacd mamelacd status --config ...`。DB のファイルの所有者を変えないため）。`state_db` がなければ作らず、そう言う。
  - 最後の poll の終わりが `interval` の 3 倍より古く、次の予定（レート制限の待ちなど）も過ぎていれば、`PROBLEM: no poll finished for ...: mamelacd may be stopped or stuck (MAM-GIT-0501)` と出る。見る先は `systemctl status mamelacd` と `journalctl -u mamelacd -n 100`。poll が走っているあいだは `running since ...` と出る（長い apply かもしれない。3 倍を超えれば注意が出る）。
  - poll が失敗し続けていれば、何回目か、いつから、理由が出る。固定した ID と違うアカウントが使われたときも出る。
  - `PROBLEM` が 1 つでもあれば、終了コードは 1。監視から呼べる。
- **ログ:** 何も変わらなくても、10 分に 1 行、`mamelacd: alive: ...`（何回 poll したか、最後の所要時間、次の予定、各 dir の状態）を出す。同じ理由で失敗し続ける poll は、最初の 1 回だけ全文を出し、10 分ごとに「still failing the same way, N poll(s) since ...」と 1 行にまとめ、直ったとき 1 回だけ「polls work again」と出す。
- **起動の行:** 起動時に、見る先（`mamelacd status --config ...`）を 1 行で言う。

### GitHub のトークンが失効したとき・入れ替えるとき

トークンが 401 になると、`MAM-GIT-0001: GitHub GET ... answered 401: the token was revoked or has expired, or it has no access to <repo>. Make a new token (...), write it to <token_file>, then send mamelacd a SIGHUP ... or restart it` と出る（その poll は止まり、同じ理由の繰り返しは上のとおり 1 行にまとまる）。入れ替えの手順は、再起動なしで次のとおり。

1. GitHub で、そのリポジトリだけの新しい fine-grained token を作る（権限は「用意」の 4）。
2. `/etc/mamelacd/github-token` を新しいトークンで書き換える（所有者 `mamelacd`、0600）。
3. 次のどれかで、mamelacd に読み直させる。
   - 何もしない: 401 のときは、トークンのファイルを読み直し、変わっていればそのまま使う（次の poll で自動）。
   - `systemctl kill -s HUP mamelacd`（SIGHUP）: すぐ読み直して、すぐ poll する。トークンがまだ有効なうちに入れ替えるときは、これを使う。
   - `systemctl restart mamelacd`。
4. 古いトークンを GitHub で失効させる。

ファイルが読めない・空のときは、使っているトークンのまま、ログに理由を出す。

## 健康を見続ける（`health_interval`、`notify_webhook_file`、ADR 0020）

`health_interval`（既定 10 分）ごとと、apply のすぐ後に、ブランチの先頭の各宣言の健康を `mamela api` に聞く。`mamela health <pome-dir>` と同じ処理で、観測し、プロバイダーの guard を実行し（読み取りだけ）、何も保存せず、何も変えない。信頼しない先頭と評価できない先頭は聞かない。

公開リポジトリでは、設定例の `health_status = "state"` を勧める。既定の `"summary"` では、理由に含まれるホスト名や使用量が GitHub の commit status から読める場合がある。`"state"` を指定すると、次の正常な健康チェックから `mamela/health: <dir>` の説明を `ok`、`unknown`、`degraded`、`unhealthy` のいずれかに限定する。成功・失敗の判定は変わらない。過去の status は残る。ディレクトリ名、他の status、PR コメント、通知先、ログやローカルの表示は別途公開範囲を確認する。

- **健康とは:** 資源ごとの `ok`・`degraded`（動いているが、見るべきことがある）・`unhealthy`（すべきことをしていない）・`unknown`（分からない）と、理由コード（`MAM-HEALTH-*`、プロバイダーの `PVE-*` など）。出どころは、プロバイダー（返すものだけ。返さないプロバイダーの資源は `unknown`）、ノード拡張（既存の k3s: k3s が動いていない、node が Ready でない、etcd が読めない・メンバーが healthy でない・宣言の server と違う、版上げの失敗）、本体の規則（mamelet が報告しない・報告が古い・revision を拒む、`running` と宣言したサービスが動いていない、guard の warn・block）。宣言全体は、最も悪い資源の状態になる（`unknown` は、何も言わないだけなので、ほかに状態があれば数えない）。
- **commit status:** 先頭のコミットに `mamela/health: <dir>` を付ける。deploy の `mamela/<dir>` とは別の context である。ok と unknown は success、degraded と unhealthy は failure で、既定の description は最も悪い資源の最初の理由（140 文字まで、`; +N more`）。同じ説明は 2 度付けない。トークンの権限は Commit statuses だけでよい。
- **ログ:** 状態が変わったときだけ、1 行（`mamelacd: health of lab/k3s: ok -> unhealthy after 3h0m0s: ...`）。最初の確認も 1 行。聞けなかったとき（API が答えない、評価できない）は、同じ理由を 1 度だけ（`MAM-HEALTH-0401`）。
- **`mamelacd status`:** 各宣言の状態、いつからか、最後に見た時刻、悪い理由、通知が残っているかを出す。健康が悪くても、`mamelacd status` の終了コードは変わらない（mamelacd 自身の健康だけを言う）。
- **通知（任意）:** `notify_webhook_file` に webhook の URL を 1 行で置く（所有者 `mamelacd`、0600。URL は秘密で、ログにもエラーにも出さない。送るたびに読み直すので、入れ替えに再起動は要らない）。状態が変わると、JSON を POST する。`content`（Discord）と `text`（Slack）に同じメッセージ（短い要約に収まらないときは理由を含め最大 1,900 文字）、ほかに `repo`・`dir`・`commit`・`state`・`previous`・`since`・`summary`・`reasons`。
  - 新しい状態は、`notify_settle`（既定 30 分）続いてから送る。閾値の近くで行き来する健康（ホストの空きメモリが guard の最小値の前後にあるなど）を、行き来のたびに送らない。続く前に前に送った状態に戻れば、何も送らない。`unhealthy` だけは待たずに送る。commit status とログは、確認ごとに今の状態を出す（待たない）。`mamelacd status` は、待っている変わり目と、いつまで続けば送るかを出す。
  - 宣言ごとに 5 分に 1 度まで。その間に揺れたら、5 分後の状態だけを送る（前に送った状態に戻っていれば何も送らない）。
  - 送れなければ、1 分おきに 5 回まで送り直し、あきらめたらログに 1 度出す（`MAM-GIT-0601`）。poll は止めない。
  - https か、ループバックへの http だけ。リダイレクトは追わない。
  - 健康な状態で始まったときは送らない。設定がなければ、commit status とログだけ。
- **古い `mamela`:** API に health がない（404）と、`MAM-HEALTH-0402` を 1 度だけ出して、健康を見ずに動き続ける。`mamela` を更新して mamelacd を再起動する。

**健康は何も決めない。** 承認しない、止めない、apply しない。`mamela/health: <dir>` が failure でも、同期（`mamela/<dir>`）は進む。ブランチ保護の必須チェックにしない。

**failure になったら:**

1. Control Plane のホストで `mamela health <pome-dir>`（または `mamelacd status`）で、どの資源が、なぜかを見る。
2. 理由コードの対処は [reason-codes.md の MAM-HEALTH](reason-codes.md#mam-health--健康adr-0020) にある。よくあるもの:
   - `MAM-HEALTH-0101`・`0102`（mamelet が報告しない）: マシンのコンソール、`journalctl -u mamelet`、Control Plane に届くか。
   - `MAM-HEALTH-0201`（サービスが止まっている）: `journalctl -u <service>`。ずれとして plan にも出る（`self_heal` があれば戻す）。
   - `MAM-HEALTH-1002`〜`1004`（k3s）: `kubectl get nodes`、etcd のメンバー。版上げはこの間止まる（ADR 0019）。
   - `MAM-HEALTH-0301`・`0302`（guard）: `mamela guard <pome-dir>` と、プロバイダーの文書（Proxmox なら PVE-*）。
3. 直れば、次の確認（`health_interval` 以内）で success に戻り、通知がある。

## 宣言から指すファイル

宣言は、長い unit や YAML を、拡張子のあるファイルのまま宣言の Pome に置き、`contentFrom` で相対パスで指せる（Mamela Pome の `m.file_from`〔`with m = nodes.Machine(node)` の effect `Mamela.Files`〕と `Mamela.systemd_service_from`。0.4.1 から。規則は [graph-schema.md の「ファイルから取り込む」](graph-schema.md#ファイルから取り込むcontentfrom)）。

- **送るもの:** mamelacd は、コミットのツリー（GitHub の tarball）をそのまま `mamela api` に送る。宣言のディレクトリの `.emel` 以外のファイルも入っている。`mamela api` は、ツリーを展開するとき、リンク・特殊なファイル・ツリーの外へのパスを含むツリーを丸ごと断り（通常のファイルとディレクトリだけ、合計 256 MiB、20,000 個まで）、評価はその宣言のディレクトリ（`dirs` の 1 つ）だけを読む。リポジトリの別の場所のファイルは指せない。
- **コミットする:** 評価するのはコミットのツリーだけである。手元で `mamela plan` が通っても、コミットしていない（`.gitignore` にある）ファイルは Control Plane にない（MAM-EVAL-0501）。秘密を置いたファイルを指さない（中身は plan のコメント、DB、revision に平文で残る）。
- **リンクにしない:** 手元でもシンボリックリンクは断る（MAM-EVAL-0503）。手元と Control Plane で評価が食い違わないように。
- **digest:** 中身が同じなら、`content` に書いた宣言と同じ Graph・plan になる。宣言を `content` から `contentFrom` に移しても、plan は in sync のまま（中身が同じなら）。

## しないこと

- **明示操作・取り込み:** 再起動・引き継ぎ・削除の明示操作（`mamela act --confirm`）と `mamela import terraform` はしない。`mamela api` にもその呼び出しはない。
- **削除の承認:** 宣言から消した物の削除（[ADR 0013](adr/0013-removal-deletes.md)）は、plan に載り、PR のコメントにもそう書かれるが、コメントでは承認できない。Control Plane のホストで `mamela approve <digest>` を実行する。承認のあとにマージされれば、mamelacd が apply する。
- **信頼できない先頭:** 信頼する作者の PR のマージでない先頭（直接の push、ほかの作者の PR）は plan しない。

## 前提と信頼の範囲（ADR 0012 の 6）

- **ブランチ保護:** 直接 push の禁止とレビュー必須は、GitHub のブランチ保護に任せている。mamelacd は、先頭が信頼する作者の PR のマージコミットであることしか確かめない。
- **古い PR のマージ:** マージ元の PR は、まず直近 30 件の closed の PR から探す。そこになく、先頭が宣言にとって新しいとき（承認方式で、1 度だけ）は、100 件ずつ 5 ページ（500 件）まで、さかのぼって探す。それより古いマージが先頭になっていると、その先頭は信頼されない扱いになり、plan しない。
- **承認者・作者は login と GitHub の数値 ID（`MAM-GIT-0301`）:** 設定は login のままだが、初めて見たときに、各 login の数値 ID を GitHub に聞いて `state.db` に固定する。以後、PR・承認コメント・コミットの作者の ID が、固定した ID と違えば、同じ login でも信頼しない。改名で空いた旧 login を別の人が取っても、承認権限は得られない。違うアカウントが使ったことは、1 度だけログに出し、`mamelacd status` に残る。アカウントを作り直した、などで固定を動かすときは `mamelacd repin --config <toml> --login <login>`（次の poll で、その時点の ID を固定し直す。稼働中の mamelacd は再起動しなくてよい）。固定するのは初回の問い合わせの答えなので、`mamelacd` を初めて動かす前に、login が本人のものか確かめる（ログに `pinned @alice to GitHub account id N` と出る）。数値 ID は、承認者を記録する `github:<login>`（Control Plane の記録）には影響しない。固定は mamelacd の `state.db` にあるので、それを失えば（[recovery.md](recovery.md) のとおり、バックアップには含まれない）、次の poll の初回の問い合わせで作り直される。そのときも、先に login が本人のものか確かめる。
- **mamelacd が乗っ取られると:** API の範囲内で、好きな宣言を plan し、承認者になりすまして承認し、apply できる。人の承認という関門は破られうる。ただし、物の削除を含む plan は承認できない（API が断る）ので、削除はできない。policy・guard・カタログ、資格情報と状態の秘匿、明示操作・取り込みをしないことは破られない。承認の身元を mamelacd を信じずに確かめるのは、ADR 0011 の署名（未実装）である。

## 試すとき

一度だけ GitHub を読むには、次を実行する。

```sh
mamela api --socket /tmp/mamela-api.sock --db ... --providers ... --site ... &
mamelacd once --config mamelacd.toml   # mamela_socket = "/tmp/mamela-api.sock"
```

テストは次の三つで行う。

- **`cmd/mamela/api_test.go`:** 偽の GitHub（`internal/gitops/fakegithub`）と例の kv で、PR → plan → 承認 → マージ → apply を、`mamela api` と mamelacd の通しで確かめる。`cmd/mamela/contentfrom_test.go` は、ファイルを指す宣言（`contentFrom`）のツリーを API で plan し、中身を書いた宣言と同じ revision になること、コミットにないファイルと Pome の外を断ることを確かめる。`cmd/mamela/pin_test.go` は、sha256 を `mamela.sum` に任せた宣言のツリーを API で評価し、ツリーの `mamela.sum` から埋めた revision が sha256 を書いた宣言と同じになること、`mamela.sum` がなければ `mamela pin <declaration>` を示すことを確かめる。
- **`internal/gitops`:** 偽の API で、先頭の扱いを確かめる。偽の GitHub（`fakegithub`）は、`per_page` とページング（Link）、更新時刻（`updated_at`、Date）、アカウントの数値 ID と改名、レート制限（403 と X-RateLimit-*、Retry-After）、5xx、リクエストの記録を模す。模さない偽物は、これらの欠陥（監査 A7）をすり抜けた。
- **`cmd/mamelacd`:** `status`、`repin`、SIGHUP によるトークンの読み直しを、実際のソケットと偽の GitHub で確かめる。
- **`internal/api`:** API の拒否を確かめる。
