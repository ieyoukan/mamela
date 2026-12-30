# ADR 0014 — push で同期する（`sync = "push"`）

- 状態: Accepted（2026-11-15）
- 日付: 2026-11-15
- 対象: ADR 0010・0012（mamelacd）、0013（削除の承認）

## 文脈

ADR 0010・0012 の同期は、PR で plan を読み、承認者がコメントで承認し、マージで反映する。家の環境のように、書く人も承認する人も一人で、リポジトリの `main` に直接 push するだけでよい使い方では、PR とコメントが手間になる。Argo CD の自動同期（auto-sync）に当たるものが要る。

## 決定

mamelacd の設定に `sync = "push"` を足す。既定は `"approval"`（これまでの動き）で、push は選んだときだけ使う。

- **先頭が承認になる:** ブランチの先頭のコミットの作者（GitHub が割り当てる login）が `authors` にいれば、その先頭を plan し、変更がある plan は、その作者の名前（`push:<login>`）で承認する。次の poll で apply する（段階が複数あれば、段ごとに繰り返す）。PR もコメントも要らない。結果は commit status に出る。
- **削除は承認しない:** 削除を含む plan は push では承認しない（API も断る。ADR 0013）。commit status に `mamela approve <digest>` を出す。Control Plane のホストで承認すると、次の poll で apply する。
- **k3s のマニフェストも承認しない（2026-12-30 追記）:** `NodeK3sManifest` は k3s が cluster-admin で適用する。push で承認すると、ブランチに書ける人がクラスタの管理者になる。削除と同じく API が断り（MAM-API-0201）、Control Plane のホストの `mamela approve` だけが承認する。ホストに限る操作はこの 2 つで、設定では増減しない。
- **承認しないもの:** block のある plan、作者でない（または GitHub のユーザーでない）コミットの先頭は、plan も承認もしない（HeadUntrusted）。
- **PR との関係:** PR の plan とコメントの承認は、これまでどおり動く。`sync = "push"` のときは、作者のマージコミットの先頭も、push と同じに承認される。
- **変わらないもの:** 本体の policy・guard・カタログ・許可、実物が違えば plan し直す、先頭だけを apply する、は同じである。

## 信頼の範囲

- **信頼の根は、ブランチへ書ける人:** コミットの作者は、コミットが言っているとおりで、mamelacd は署名を確かめない。ブランチに書ける人は、作者を名乗れる。したがって `sync = "push"` では、ブランチへの書き込み権限が、変更を承認する権限になる。ブランチ保護で直接 push を禁じていると、この方式は使えない（保護は、force push と削除の禁止だけにする）。
- **mamelacd が乗っ取られたとき:** ADR 0012 の 6 と同じである。承認の身元を信じずに確かめられるのは、署名（ADR 0011 の 10、未実装）だけである。
- **削除:** どちらの方式でも、承認は Control Plane のホストだけである。GitHub 側が乗っ取られても、物は消えない。
- **使う場面:** 書く人が一人で、リポジトリの書き込み権限を自分だけが持つ環境。複数人で運用するなら `"approval"`（PR とレビュー）を使う。

## 検討したが採らなかったもの

- **push でも承認コメントを要求する:** 先頭のコミットにはコメントを付ける PR がない。承認の手間が増えるだけである。
- **削除も push で承認する:** 「GitHub 側が乗っ取られても削除はできない」（ADR 0013）を崩す。
- **コミットの署名を要求する:** 署名の確認は ADR 0011 の 10 で、本体が確かめる形にする。mamelacd が確かめても、乗っ取られれば意味がない。

## 追記（0.3.2、2026-11-17）

- **自動の承認には上限がある:** push が承認した plan の apply が、同じ変更のまま `retry_max + 1` 回続けて戻ってくる（stale になる、または apply したのに同じ plan が出る）と、それ以上は承認しない（`MAM-GIT-0101`）。承認が自動であるぶん、止める側も自動でなければ、世界が変わり続けるとき（別の apply と取り合うとき）に、poll のたびに apply し続ける。止まったあとは、新しいコミットか、ホストでの承認で動く。ADR 0012 の追記を見る。
- **`self_heal = false` はずれの修復すべてに効く:** 以前は、直前の状態が in sync のときだけ、ずれを戻す plan を承認しなかった。ずれを見つけたあとに、waiting・blocked・plan できなかった・失敗を経ても、戻し終わるまで、ずれの plan は push で承認しない（head に「ずれを戻している」記録を持つ）。ホストが承認した戻しの、次の段も同じ。新しいコミットの段は、これまでどおり push が承認する。
- **評価の失敗の理由:** PR のない先頭（直接の push）で評価に失敗したとき、理由は commit status の description とログと（権限があれば）コミットへのコメントに出る。評価器が一時的に使えないだけなら、宣言のせいにせず、`retry` の間隔で評価し直す。
- **作者の身元:** コミットの作者は、login に加えて GitHub の数値 ID も、固定した ID と照合する（ADR 0012 の追記）。名前を引き継いだ別のアカウントのコミットは、自動の承認にならない。

## 追記（提案: #91、push の承認範囲を絞る）

- 状態: Proposed（2026-12-22、[#91](https://github.com/ieyoukan/mamela/issues/91)）

### 問題

現在の `sync = "push"` は、`internal/gitops/head.go` の `approveByPush` が plan 全体を `Approve(ctx, p.Digest, "push:"+h.by, ttl)` で承認する。そのため README の 1 行修正のような push でも、すでに承認待ちだった `NodeAptUpgrades` の更新やずれの修復（`self_heal` が有効でない場合でも、新しいコミットとして `h.drift` が `false` になる経路）が同じ plan に入って一緒に適用される。

### 設計（Phase 1: fail-closed な plan 全体のゲート）

承認の digest モデル（plan 全体で 1 承認）は変えず、**push が承認してよいかどうかを、Graph の差分から判定する**。

1. **基準（最後に同期した Revision）の保存:** `mamelacd` の DB に宣言（`repo, dir`）ごとの `base_revision`（最後に in sync を確認した Head の Revision digest）を保持する。
   - **apply の成功では進めない。** 1 つのコミットの変更は段に分かれる。既存の k3s の版上げは 1 台ずつ別の plan になり、1 台目の apply で基準を進めると、2 台目からは「基準から変わっていない」と判定されて push で承認されず、版が混ざったまま止まる。
   - `heads` は最新コミットの `revision` に上書きされるため、別列（例: `capabilities` 表または `synced_heads` 表）に分ける。
2. **Graph 差分の計算（`mamela api`）:** `mamela api` に読み取り専用の `POST /v1/graph-diff`（入力 `{base_revision, head_revision}`、出力 `{base_known, changed, added, removed}`）を足す。
   - 比較は正規化済み Graph のリソース ID 単位で行う（git diff ではない。Emela の定数変更による複数リソースへの波及を正しく拾うため）。
   - `base_known` が `false`（初回、または CP 側の保持期間切れで `revisions` から消えている）なら、**push では承認しない**（ホスト承認へ回す）。
3. **plan の対象リソースの明示:** `api.Planned` に `change_resources`（`StatusChange` となるリソース ID の一覧。読み取り用メタデータ）を足す。
4. **判定規則:**
   - `p.Changes > 0` であり、かつ `base_known == true`、かつ `change_resources` の**すべて**が `changed ∪ added` に含まれるときだけ、`push:<login>` で承認する。
   - `base_revision == head_revision`（README 修正など、Graph が変わっていないコミット）なら `changed ∪ added` は空になるため、`p.Changes > 0` の plan は push で承認しない。
   - `change_resources` に基準から変わっていないリソース（承認待ちの `NodeAptUpgrades`、ドリフト修復など）が 1 件でも含まれていれば、plan 全体は push で承認せず、ホスト承認を待つ。
   - `commit status` には「push で承認した n 件」または「このコミット外の変更 m 件を含むため保留（ホストで `mamela approve`）」と内訳を出す（新しい理由コードは実装時に `docs/reason-codes.md` に割り当てる）。
5. **削除との関係:** 削除（`p.Removals > 0`）はこれまでどおり API 自体が承認を拒む（ADR 0013）。

### Phase 2（必要になったら）

同じ plan に「今回のコミットで変わったリソース」と「無関係な承認待ち（apt 更新など）」が混在したとき、前者だけを進めたい需要が強くなれば、対象リソースで絞った別 plan を作る仕組みを検討する。Phase 1 は安全側に倒して保留する。

### 検討すべき論点（レビュー待ち）

- **依存先の波及:** マシンや親リソースを変えたときに、spec 自体は変わっていない子リソース（`NodePackage` 等）の操作が `StatusChange` に出るケースをどう扱うか。まずは直接の Graph 差分だけに絞り、実運用で引っかかるケースが見えたら `node` / `after` の扱いを見直す案を推奨する。
- **`NodeAptUpgrades` の運用:** 「次の関係ない push で承認される」という暗黙の挙動をやめ、ホストの `mamela approve`（#92）で明示的に承認するか、明示的な更新ポリシーで自動化するかを切り分ける。
- **初回導入・保持期間切れ:** `base_known == false` を常にホスト承認に倒すことでよいか（設定で選べるようにするか）。

