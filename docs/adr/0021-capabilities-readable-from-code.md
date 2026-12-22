# ADR 0021 — 宣言ができることを、コードから読めるようにし、Mamela が守る

- 状態: Proposed（2026-12-12）
- 日付: 2026-12-11
- 対象: ADR 0002・0008（プロバイダーの契約とカタログ）、0006（本体は基盤を知らない）、0016（ノード拡張）、0017（capability で書く宣言。その「残る課題」の、名指しした guest の権限の場所）、0019（既存の k3s の順番）、0022（宣言の順、`UpgradeOrder`）、0012・0014・0020（mamelacd、push での同期、通知）
- 互換: プロバイダーの契約に**足すだけ**。足したものを書かないプロバイダーは、今までどおりすべての操作が挙がる。`mamela.caps` がない宣言は、今までどおり plan される（1 行の案内が増える）。

## 文脈

宣言を読む人（レビューする人、AI の書いたものを確かめる人）が、リポジトリをオフラインで読んで、その宣言が**何をしうるか**を確実に知りたい。そして、Mamela がそれを守ってほしい。

今の `mamela check <pome-dir>` は、「May need when applied（各資源が至りうるすべての操作）」を出す。本番の宣言で、二つの不正確さが見つかった。

1. **権限の場所が違う。** guard の設定で運用者が名指しした Proxmox の guest（`named_vm`・`named_lxc`、site の pool の外）について、`configure-vm proxmox VM.Config.CPU, ... on /pool/mamela-lab` と出る。実際の ACL は `/vms/<vmid>` にしかない（mamela-proxmox の docs/lab.md: 名指しした guest の role は `/vms/<vmid>` だけ）。ADR 0017 の「残る課題」に挙げていたものである。
2. **至りえない操作が挙がる。** `Proxmox.existing_vm_of(name, vmid)` の `ProxmoxExistingVM`（cores・memory・disk・onboot・power がすべて `None`、つまり何も管理しない）にも、`configure-vm`・`grow-vm-disk`・`start-vm`・`shutdown-vm` が挙がる。宣言が書いたもので絞れていない。

また、今の出力は「読めば分かる」だけで、守るものがない。宣言を変えたコミットで、できることが増えたかどうかを、差分として見る手段もない。

## 決定

### 1. プロバイダーの契約に足すもの（データ。プロバイダーの作者が書く）

ADR 0008 と同じく、資源の種類ごとの知識はプロバイダーの作者が書くデータである。本体は、その形と、それを使った強制だけを持つ（ADR 0006）。マニフェスト（`mamela-provider/v1` の `Manifest`）に、次の三つを足す。

| 足すもの | 場所 | 意味 |
|---|---|---|
| `when` | 操作（`Operation`） | その操作に至りうるのは、資源の spec がこの条件のどれかを満たすときだけ |
| `when` | 要るもの（`Need`） | その権限を使うのは、spec がこの条件のどれかを満たすときだけ |
| `cases` | 対象（`Target`） | spec が `when` を満たす資源では、権限の場所が `ref` の代わりにこちら（最初に満たしたもの） |

条件（`SpecTest`）は、spec の最上位のメンバー一つについて言う: `{"field": "cores"}` は「書いてある（null でない）」、`{"field": "power", "oneOf": ["running"]}` は「値がどれか」。値は、文字列ならその中身、ほかは JSON の文字列（書いていないメンバーは `null`）。

Proxmox の `ProxmoxExistingVM` では、次のように書く（mamela-proxmox の別の PR）。

```json
{"op": "start-vm", "when": [{"field": "power", "oneOf": ["running"]}], ...}
{"op": "grow-vm-disk", "when": [{"field": "diskGib"}], ...}
{"capability": "VM.Config.CPU", "when": [{"field": "cores"}],
 "target": {"type": "proxmox-acl", "ref": "/pool/{pool}",
            "cases": [{"when": [{"field": "named", "oneOf": ["true"]}], "ref": "/vms/{vmid}"}]}}
```

`configure-vm` は、何も管理しない VM でも残る。外されたタグを戻すのがこの操作だからである（`VM.Config.Options` だけを使う）。至りうるものを消すことはしない。

**分からないときは、今までどおり（広い側）にする。** 次のどれでも、その `when` は無いものとして扱い（操作と権限は挙がる）、`cases` は使わない（`ref` の場所）。

- spec が JSON の object として読めない
- 種類が spec のフィールドを宣言していない（`Kind.spec` がない）
- 条件が、宣言していないフィールドを名指す

マニフェストの検査（`Manifest.Check`）は、spec のない種類の `when`・`cases`、宣言していないフィールド、`unsupported` の操作の `when`、空の `ref` を断る。作者の綴りの誤りで、挙がるものが黙って減ることはない。`ref` は最も広い場所で、`cases` が狭い場所を言う。どちらが広いかを本体は判断できないので、これは作者の約束である。

**本体が守る。** host は、diff が返した変更（とプレビュー）の操作が、その資源の spec で至りえないもの（`when` を満たさない）なら、diff ごと断る（MAM-PRV-0003、プロトコル違反。明示操作を diff が返したときと同じ扱い）。`mamela check` が挙げなかった操作は、plan に入らない。`mamela act` の明示操作も、宣言にある資源なら同じく断る。権限（`Need`）の `when` と `cases` は、今の `needs` と同じく、作者が言う「使う権限」である。Proxmox の ACL のような外の仕組みと guard が守るもので、本体は要求ごとの照合をしない。

**古い組み合わせ。** host は provider の結果を厳格に読む（知らないメンバーを断る）。新しいプロバイダーが古い Mamela に `when` を返すと、起動できなくなる。そこで ADR 0020 の `health` と同じく、host は `describe` で `when: true` と伝え、プロバイダーの SDK はそのときだけ `when`・`cases` を含めたマニフェストを返す。古い host には、今までのマニフェストが返る（操作は絞られないが、動く）。

### 2. capability の集合

宣言の capability は、次の 5 種の行の集合である。Graph、各プロバイダーのマニフェスト（外部のものはツリーの Pome のプログラム、ノードのものは Mamela 自身）、ノード拡張の記述（3）だけから決まる。site、policy、観測、時刻は使わない。同じ入力からは、同じ行が、同じ順に出る。

| 種類 | 例 | 何か |
|---|---|---|
| `resource` | `resource ProxmoxExistingVM k3s-server-1 (proxmox)` | 宣言する資源と、その provider |
| `operation` | `operation ProxmoxExistingVM k3s-server-1: reboot-vm (explicit: only mamela act --confirm)` | 至りうる操作。明示操作、引き継ぎ、削除（ADR 0013）はそう書く |
| `permission` | `permission ProxmoxExistingVM k3s-server-1: configure-vm: proxmox VM.Config.Options on /vms/201` | provider が API で使う権限と、その場所 |
| `action` | `action NodeK3sExisting k3s-server-1/k3s: k3s.upgrade-existing: k3s.upgrade-existing k3s v1.34.13+k3s1 of cluster home on node k3s-server-1; only if mamela:k3s.sha256 = <64 hex>` | mamelet が署名した revision で許されること、と条件 |
| `order` | `order k3s.upgrade-existing (cluster home): one member at a time: ...` | 拡張が守る順番（3） |

入れないもの（変わっても、できることは変わらないもの）:

- `unsupported` の操作（行われない）、`note`（人への説明。文が変わるたびに差分になる）、`always`（「場合による」）
- provider の版と digest。プログラムとカタログは運用者が固定する（ADR 0015）。版が変わっても、操作と権限が同じなら同じである
- すべての grant に付く条件（その node だけ、承認した操作 1 回だけ、期限まで。ノードの provider の `GrantConditions`）。ファイルの先頭のコメントに一度だけ書く
- 宣言の中身そのものの digest。`NodeFile` の内容の sha256 は、その中身が同じコミットのリポジトリにあり、レビューで読める。拡張がその条件のキーを本体に登録する（linux の `mamela:linux.file.sha256`、`caps.Extension.Content`）。ファイルの capability は、パスで決まる
- plan の時に決まる値（操作の ID、期限、変更集合）。条件の値としては、`{changeSet}` のような雛形のまま残す。plan ごとには変わらない

入れるもの: ダウンロードするものの版と sha256 は入れる。中身がリポジトリになく、sha256 だけがそれを縛るからである（k3s のリリース、`NodeArtifact`、mamelet）。k3s の版を上げるコミットは、`mamela.caps` も変える。それは「入れてよいバイナリが変わった」という、本当の変化である。

### 3. 順番の制約は、拡張が言う

ノード拡張は、計画が守る順番を、宣言だけから文にして本体に登録できる（`caps.Register(caps.Extension{Constraints: ...})`）。plan は、それを使わない（順番を決めるのは今までどおり拡張の planner）。`mamela check`、`--diff`、`mamela.caps` がそれを出す。

`k3s-existing` は次を言う。順番は、plan の関門が使う一つの関数 `UpgradeOrder`（ADR 0022: server、そのあと agent、それぞれ宣言の順。宣言に順がない K3s 0.2 では名前の順）から読み、宣言の順なら「in the declared order」、名前の順なら「in the order of their names」と言う。宣言の順を変えるコミットは、`mamela.caps` も変える。

- `order k3s.upgrade-existing (cluster home): one member at a time: the servers k3s-server-1, k3s-server-2, k3s-server-3, then the agent k3s-worker-1, in the declared order; each after the one before runs the declared release, with every member Ready and, for a server, etcd healthy with exactly k3s-server-1, k3s-server-2, k3s-server-3 as members; never in a plan that restarts a member's machine`
- `order k3s.links-existing (cluster home): on a member only once it runs its declared release: never in the plan of its upgrade`
- `order machine restarts (cluster home): one machine at a time: the agent k3s-worker-1, then the servers k3s-server-1, k3s-server-2, k3s-server-3, each in the declared order; only with every member Ready and, for a server, etcd healthy with exactly k3s-server-1, k3s-server-2, k3s-server-3 as members, and never while an upgrade of k3s in the cluster is under way or has failed`

版は順番の行に入れない（版上げは `action` の行の版と sha256 を変え、順番の行は変えない）。

順番が planner と食い違わないことを、試験で確かめる（plan を繰り返して、上がる順と再起動の順を見る。名前の順と違う宣言の順と、順のない宣言の両方で）。

### 4. `mamela check --diff <base>`

`<base>` の宣言の capability と、今の宣言の capability を比べ、足されたもの（`+`）と消えたもの（`-`）を種類ごとに出す。

- `<base>` が既にあるディレクトリなら、その宣言を評価する。そうでなければ、宣言のあるリポジトリの git のリビジョンとみなし、`git archive` でリポジトリ全体（最上位から）を一時ディレクトリに出してから、同じ相対パスの宣言を評価する（`[replace]` の相対パスが届く）。ツリーの外を指すリンクは出さない。読めない base は `MAM-CAPS-0201`。
- 評価は今までどおりオフラインで、決定的である。`--json` は `mamela-caps-diff/v1`。
- 違いがあれば終了コード 1（`git diff --exit-code` と同じ）。

### 5. capability の lock `mamela.caps`

宣言のディレクトリ（`mamela.sum` の隣）に置く、人が読めるファイル。コミットするためのものである。

```text
# Written by `mamela caps --write`: what this declaration can do (ADR 0021). Do not edit.
# `mamela plan` refuses a declaration that can do more. Review a change with `git diff mamela.caps`.
# mamelet's actions hold only on their node, for one approved operation (unless a line says standing),
# until the node's signed revision expires.
mamela-caps/v1

resource ...

operation ...
```

- **書く:** `mamela caps --write <pome-dir>`。`mamela caps <pome-dir>` は書かずに出す。`mamela caps --check <pome-dir>` は、ファイルとちょうど同じでなければ 1 で終わる（CI 用）。
- **形:** 1 行が 1 つの capability で、どの行も一人で意味が分かる（`git diff` の行だけで読める）。行は種類の順、種類の中は文字の順。種類の間に空行 1 つ。ファイルは書いたときの形でなければ断る（`mamela.sum` と同じく、人が直すものではない）。
- **plan が守る:** `mamela plan`（と、mamelacd が使う局所 API の plan）は、評価して provider を起動したあと、観測の前に、Graph の capability をファイルと比べる。

| 状況 | 結果 |
|---|---|
| ファイルがない | 今までどおり plan する。`MAM-CAPS-0104` の 1 行の案内（stderr） |
| ファイルの形が違う | 断る（`MAM-CAPS-0103`）。何行目が何か |
| ファイルにない capability がある | 断る（`MAM-CAPS-0101`）。何が足りないかを行で出し、直し方（`mamela caps --write`、`git diff mamela.caps` を読んでコミット）を言う |
| ファイルが、今の宣言にない capability も挙げる | plan する。`MAM-CAPS-0102` の警告（書き直すと、ファイルが宣言どおりになる） |

- **Control Plane が計算する。** 比べる capability は、Control Plane が評価したツリーから計算する。リポジトリのファイルは「何を許すか」の申告であり、「何ができるか」の出どころではない。
- **何が守られるか:** コミットの `mamela.caps` は、レビューされた「この宣言ができること」の上限である。上限を超える宣言は plan されない（mamelacd の自動の承認にも届かない）。`git diff mamela.caps` が、そのコミットの capability の差分になる。
- **守られないもの:** `mamela act`（ホストで人が名前を打ち直す明示操作）は、lock を見ない。lock は自動の道（plan とその承認）を縛る。
- `mamela check` は、lock の状態（ない、ちょうど同じ、多すぎる、足りない、読めない）と順番の行も出す（`--json` の `capabilities`・`lock`）。

### 6. mamelacd

- **局所 API の plan が capability を返す。** `Planned.capabilities` に、Control Plane が評価したツリーの capability の行を入れる。古い API は返さない（mamelacd は「分からない」とする）。API の版（`mamela-api/v1`）は変えない（足しただけ）。
- **基準は、最後に apply した先頭。** mamelacd は、宣言ごとに、最後に apply が成功した先頭の capability を覚える（自分の DB）。plan が in sync で、capability が基準を超えないときも、基準をその先頭にする（最初の基準もこうして決まる）。
- **違えば知らせる。** 先頭の capability が基準と違えば:
  - ログに 1 度だけ出す（`MAM-GIT-0701`。先頭と内容が同じなら 2 度目は出さない。status も同じ）。
  - 先頭のコミットに、deploy の `mamela/<dir>` とも健康の `mamela/health: <dir>` とも別の commit status `mamela/capabilities: <dir>` を付ける。いつも success（知らせるだけ）。description は 140 文字までの要約（`+4 k3s.links-existing (k3s-server-1..)`）。同じでも、新しい先頭には「unchanged since <sha>」を付ける。
  - 増えたとき（足された行があるとき）は、`notify_webhook_file` の webhook に POST する（ADR 0020 と同じ送り方。`event: "capabilities"`、`added`、`removed`）。失敗は、次の poll 以降に 1 分おきに 5 回まで送り直す（`MAM-GIT-0704`）。
  - PR の plan のコメントにも、基準との差分を書く。
- **増えた plan を push で承認しない（任意）。** 設定 `capability_expansion = "host"`（既定は `"push"`、今までどおり）を書くと、`sync = "push"` のとき、基準より capability が増えた plan を push では承認しない（`MAM-GIT-0702`）。commit status は `mamela approve <digest>` を言い、Control Plane のホストで承認すると、次の poll で apply する（削除を含む plan と同じ、ADR 0013・0014）。API が capability を返さない（古い）ときと、基準がまだないときも、増えたとみなす（分からないものを自動にしない）。古い API は、この設定のときだけ 1 度ログに出す（`MAM-GIT-0703`）。`sync = "push"` でない設定に書くと、読み込みで断る。

**実装の置き場所。** 行と差分（`Item`、`Set`、`Compare`、`Summary`）は `internal/caps/capset` にあり、Graph もプロバイダーも知らない。mamelacd は API が返した行をこれで比べる（mamelacd は本体のほかの部分を取り込まない）。計算（`caps.Of`）と拡張の登録（`caps.Register`）、lock の読み書きは `internal/caps`。

## 結果

- `mamela check` は、名指しした guest の権限を `/vms/<vmid>` に、何も管理しない既存の VM の操作を `configure-vm`（タグを戻す）と明示操作だけに絞って出す。プロバイダーが新しい契約を書いたときだけである。
- 宣言のリポジトリに `mamela.caps` を置けば、そのファイルが、レビューされ、強制される「できること」の文になる。できることが増えるコミットは、`mamela.caps` も変えなければ plan されない。
- mamelacd は、先頭の capability の変化を、ログ・commit status・webhook で知らせ、選べば、増えた plan をホストの承認に回す。
- ノードの provider のマニフェストは変わらない（digest も変わらない）。足した `when`・`cases` は、書いたプロバイダーのマニフェストの digest だけを変える。
- mamela-proxmox は、Proxmox Pome 0.3.3 で、名指しした guest の `cases` と、`ProxmoxExistingVM`・`ProxmoxLXC` の `when` を書く。Mamela のこの版を要する（古い Mamela には絞らないマニフェストを返す）。

## 検討したが採らなかったもの

- **`Need` を場所ごとに複製し、`when` だけで分ける:** 「pool の権限は、名指しでなく、かつ cores を書いたときだけ」のように、条件の「かつ」が要る。`when` は「どれか」なので書けない。場所を `cases` に分けると、どちらも一つの条件で足り、`ref`（今の場所）を読むプロバイダーのコード（bootstrap、guard の権限の照合）を変えなくてよい。
- **条件に「かつ」と「否定」を持たせる:** 今の Proxmox で要るのは「書いてある」と「値がどれか」だけである。必要になったら足す。
- **lock とちょうど同じでなければ断る:** 宣言から何かを消したコミットで、lock を書き直し忘れると plan が止まる。消すのは安全側なので、警告にした（`mamela caps --check` は CI で厳しく見られる）。
- **lock に digest（Graph、マニフェスト、プログラム）を入れる:** 関係のない変更のたびに変わる。何ができるかが変わったときだけ変わるものにした。
- **lock に何も書かず、plan の承認だけで足りるとする:** 承認する人は plan（今回の変更）を読むが、宣言が将来の plan で何をしうるか（ずれを戻す、版を上げる、明示操作）は plan に出ない。
- **Control Plane の API が、増えた plan の承認を断る（削除と同じ場所で）:** mamelacd が乗っ取られても増えた plan が承認されない、より強い守りになる。ただし Control Plane は「最後に apply した先頭」を知らない（mamelacd の概念）。宣言の stack ごとに apply した Graph から計算すればできるので、残る課題にした。
- **Graph に capability を載せる（WASM が言う）:** 評価の自己申告は信用できない（ADR 0017）。Control Plane が Graph とマニフェストから計算する。

## 残る課題

- Control Plane の側で、基準より増えた plan の、局所 API からの承認を断る（上）。
- `NodeFile` の `check`・`reload`・`restart` のような、権限の外の波及を capability の行にする（今はノードの provider のマニフェストに無い）。
- `mamela act` が lock を見ること。
- `ProxmoxVM`（Mamela が作る VM）の操作の `when`。今は `ProxmoxExistingVM` と `ProxmoxLXC` だけ。

## 追記（提案: #93、k3s の版上げを capability 増加にしない）

- 状態: Proposed（2026-12-22、[#93](https://github.com/ieyoukan/mamela/issues/93)）
- 関係: §2「入れるもの」、[PR #90](https://github.com/ieyoukan/mamela/pull/90)（digest とチェックサムファイルで防げる範囲）

### 問題

§2 では「ダウンロードするものの版と sha256 は capability に入れる」としたため、`k3s.upgrade-existing` の `action` 行に `{version}` と `mamela:k3s.sha256` が入る（`internal/ext/k3sexisting/existing_node.go`、`internal/ext/k3s/node.go`）。

その結果、k3s の版を上げるたびに `mamela caps --write` とホスト承認（`MAM-GIT-0702`）が要る。しかし実態としてホストで digest を写す人は sha256 を検証しておらず、安全性がほとんど上がらないまま手間だけが増えている。

### コードで確認できた前提

- `internal/ext/k3s/graph.go` と `internal/ext/k3sexisting/existing.go` のどちらも、ダウンロード URL を `k3s.PinnedURL(k.Version)`（`https://github.com/k3s-io/k3s/releases/download/...`）から固定生成する（`sha256` を手書きしても URL は変えられない）。
- `internal/ext/k3sexisting/existing_plan.go` の `MAM-PLAN-0208` が、ダウングレードと 2 minor 以上のジャンプを拒否する。
- したがって GitHub 側の変更で起こせるのは「`k3s-io/k3s` のリリースを 1 段上げること」に限られる。`NodeArtifact` のように URL を自由に書けるものは URL 自体が権限なので、§2 の方針をそのまま維持する。

### 設計

1. **`mamela.caps` の行から版と sha256 を外す（`k3s.upgrade-existing`）:**
   - `Object` を版に依存しない表現にする（例: `k3s release from github.com/k3s-io/k3s of cluster {cluster} (no downgrade, one minor at a time)`）。
   - `mamela:k3s.sha256` は mamelet 側の実行時検証（`grant` 条件）としては**残し**、capability 行のレンダリングからだけ省く。
   - **実装時の注意:** `caps.Extension.Content` に `k3s.KeySHA256` をそのまま足すと `NodeK3s`（`k3s.install` / `k3s.upgrade`）の行からも sha256 が消える。両方に適用して揃えるか、別のキー / kind 指定に分けるかを実装 PR で明記する（どちらも `PinnedURL` 固定なので、揃える場合は `NodeK3s` の `Object` からも `{version}` を外す）。
2. **Control Plane による GitHub 照合（`internal/pin` の再利用）:**
   - mamelacd が新しい Head を同期したとき（`(url, sha256)` 単位で 1 度だけ）、Control Plane が `internal/pin` と同じロジックで GitHub リリースの digest とチェックサムファイルを照合し、結果を SQLite に保存する。plan のたびにネットワークへは出ない。
   - 結果は 3 状態に分ける:
     - `verified`: digest とチェックサムファイルの両方が宣言の `sha256` と一致。
     - `mismatch`: いずれかが宣言の `sha256` と不一致。**plan を止めるか、push 自動承認を拒否する**（誤値・asset だけの差し替えを検知）。
     - `unverified`: GitHub API 到達不能・レート制限・digest 非対応の古い asset。`plan` 自体は止めず「未照合」と表示する（適用時は mamelet が `mamela.sum` の sha256 を必ず検証する）。
3. **移行時の一度きりの差分:**
   - 新バイナリへの切り替え初回は `action` の文面が変わるため、`mamela.caps` 上は 1 行削除・1 行追加の差分になる。この 1 回だけ `mamela caps --write` とホスト承認が必要になることをリリースノートに書く。

### 割り切り（PR #90 と整合）

- GitHub の digest とチェックサムファイルは同じリリースにあるため、**リリースそのものの乗っ取り（両方の同時差し替え）は防げない**。防げるのは値の誤り、チェックサムファイルを伴わない asset だけの差し替え、途中経路の書き換えである。
- これは現在のホスト承認でも防げていない（人が sha256 を検証していない）ため、実質的な安全水準は下がらない。

### 検討すべき論点（レビュー待ち）

- **`unverified` 時の `sync = "push"` の扱い:** (a) 再試行・ホスト承認で止める（fail-closed、推奨）か、(b) mamelet の sha256 照合を前提に通すか。
- **適用範囲:** `k3s.upgrade-existing` だけにするか、`NodeK3s`（`k3s.install` / `k3s.upgrade`）も同時に揃えるか。
