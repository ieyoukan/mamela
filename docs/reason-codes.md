# 理由コード

Mamela が止まったり拒否したりしたときに表示するコード。一度決めたコードを別の意味に使い回さない。正は `internal/graph/problem.go`・`internal/graph/warnings.go`、`internal/evaluate/errors.go`、`internal/pin/pin.go`（MAM-PIN）、`internal/policy/policy.go`、`internal/plan/plan.go`・`internal/plan/kit.go`、ノード拡張の `internal/ext/k3s`・`internal/ext/k3sexisting`・`internal/ext/linux`（linux の kind ごとに予約したコードの範囲は `internal/ext/linux/codes.go` の `reserved`。この文書の予約の行と同じであることを `codes_test.go` が確かめる）、`internal/reconcile/reconcile.go`、`internal/provider/host/errors.go`、`internal/provider/host/upstream.go`（MAM-PRV-0012）、`provider/protocol/catalog.go`（MAM-PRV-0011）、`internal/provider/external/pin.go`（MAM-PRV-0009、0010）、`internal/provider/external/trust.go`（MAM-PRV-0013、0014）、`cmd/mamela/service.go`、`cmd/mamela/revoke.go`（MAM-APR）、`internal/store/migrate.go`（MAM-DB）と `internal/provider/external/runtime.go`（MAM-SITE）、`cmd/mamela/act.go`（MAM-ACT）、`cmd/mamela/caps.go`（MAM-CAPS）、`internal/cp`・`cmd/mamela/agentcerts.go`・`cmd/mamela/newkeys.go`・`cmd/mamela/enroll.go`・`cmd/mamelet/main.go`（MAM-PKI）、`cmd/mamela/backup.go` と `internal/cp/server.go`（MAM-BAK）、`internal/health/health.go` と `internal/ext/k3sexisting/existing_health.go`（MAM-HEALTH）。

使わなくなったコードも、行を消さずに「廃止」と書いて残す。別の意味で使い直さないためである。

プロバイダーの guard の結果のコード（`mamela guard` と `mamela apply` の前後に表示する）は、プロバイダーが決める。Mamela のコードではない。Proxmox のプロバイダーの `PVE-*` は [mamela-proxmox の README](https://github.com/ieyoukan/mamela-proxmox) にある。例の kv プロバイダーの `KV-*` は `examples/kv/kvprovider` にある。以前の `LAB-*` は、Mamela 本体からなくなった（ADR 0006）。

## MAM-CLI — コマンド

| コード | 意味 | よくある原因と対処 |
|---|---|---|
| MAM-CLI-0001 | 上のどの分類にも入らない失敗（`mamela check --json` の診断） | メッセージに従う |

## MAM-EVAL — 評価

| コード | 意味 | よくある原因と対処 |
|---|---|---|
| MAM-EVAL-0001 | ツールチェーンが見つからない、または `toolchain.lock` の実行ファイルと一致しない | `mamela toolchain install`（リポジトリでは `scripts/install-toolchain.sh`）。`mamela toolchain` で、どれを使っているかを確かめる |
| MAM-EVAL-0101 | ビルドに失敗した | コンパイルエラー、Pome でない、キャッシュにない依存（ネットワークからは取らない）。宣言が受け取った capability を越えた（ADR 0017）: 受け取っていない effect の操作（E4401）、足りない capability を渡した（E4403）、名前で effect を使った（E4301）、opaque な型（`Mamela.Service`、provider の handle）を自分で作った（E2105）。Emela 0.29.0 の内部エラー（`internal error in monomorphisation`。`emela check` は通る）: 複数の effect の capability を、より少ない effect を取る handler の init に渡した。hint のとおり、レシピを handler でなく関数で書く |
| MAM-EVAL-0102 | ビルドが時間内に終わらなかった | |
| MAM-EVAL-0103 | キャッシュにある依存が Pome.lock の hash と違う（ビルドしていない） | キャッシュが書き換わった・壊れた。該当する依存をキャッシュから消し、`emela pome install`（`scripts/install-toolchain.sh`）で取り直す |
| MAM-EVAL-0104 | `Pome.toml` の `[replace]` が、Pome のないディレクトリを指している（ビルドしていない） | パスは、その `Pome.toml` のあるディレクトリからの相対。例を単体でコピーすると届かなくなる。リポジトリ全体をコピーする、パスを直す、または `[replace]` を消して `[dependencies]` の公開版を使う（Pome キャッシュに `emela pome install` で入れておく） |
| MAM-EVAL-0201 | ビルド結果を検査できない | WASI 0.3 component 以外、または読めない形式 |
| MAM-EVAL-0202 | 許可されていない import がある（実行していない） | `Std.Env` / `Std.Random` / `Std.Clock` / `Std.FileSystem` / `Std.Http` を使っている |
| MAM-EVAL-0301 | 宣言が error で終わった | 宣言の中の `fail` |
| MAM-EVAL-0302 | 宣言が defect で終わった | ゼロ除算などのバグ。ファイルや artifact の `restart`・`reload` に、別のノードの `Mamela.Service` を書いた。`nodes.Extend` で渡していない種類を宣言した（ADR 0017）。`nodes.Nodes` で渡していないノード・種類を宣言した、渡していないノード・種類の拡張を `Mamela.extend` で開いた、`nodes.Nodes` にマシンの種類を書いた（ADR 0022） |
| MAM-EVAL-0303 | 時間内に終わらなかった | 終わらない再帰 |
| MAM-EVAL-0304 | メモリ上限を超えた | 際限なく大きくなるデータ |
| MAM-EVAL-0305 | stdout に書きすぎた | Graph を 2 回以上書いている、診断を stdout に書いている |
| MAM-EVAL-0306 | Wasmtime が異常終了した | stderr の詳細を見る |
| MAM-EVAL-0401 | 2 回の評価で結果が違った | ツールチェーンか Mamela のバグ |
| MAM-EVAL-0501 | `contentFrom` が指すファイルが Pome にない（途中のディレクトリがない、ディレクトリのはずがファイル、読めない、読んでいる間に変わった） | パスは `Pome.toml` のあるディレクトリからの相対。ファイルをコミットする（Control Plane はコミットのツリーだけを評価する） |
| MAM-EVAL-0502 | `contentFrom` のパスが、Pome の中のきれいな相対パスでない（空、絶対パス、`..`、`./`・`//`・末尾の `/`、`\`、制御文字、1024 バイト超） | `files/app.service` のように、`path.Clean` した形の相対パスで書く。Pome の外のファイルは取り込めない |
| MAM-EVAL-0503 | `contentFrom` のファイル、または途中のディレクトリが、シンボリックリンク（Pome の中を指すものも） | リンクでなく、ファイルそのものを Pome に置く（mamelacd が送るツリーはリンクを含めない） |
| MAM-EVAL-0504 | `contentFrom` が、ディレクトリ・名前付きパイプ・デバイスなど、通常のファイルでないものを指す（開く前に断る） | 通常のファイルを指す |
| MAM-EVAL-0505 | `contentFrom` のファイルがテキストでない（UTF-8 でないバイト、NUL）。何バイト目・何行目かを示す | UTF-8 で保存する。バイナリは宣言のテキストにしない（リリースのバイナリは sha256 で固定した `NodeArtifact`） |
| MAM-EVAL-0506 | `contentFrom` のファイルが大きすぎる（その member の上限: `NodeFile` 256 KiB、manifest 64 KiB）、または 1 回の評価で読む中身の合計が 4 MiB を超えた | ファイルを小さくする。大きなものは sha256 で固定したダウンロード（`NodeArtifact`）か、HelmChart のマニフェスト |
| MAM-EVAL-0601 | 宣言が sha256 を書かずに任せた URL（`Mamela.artifact_pinned`、`key_sha256` が `""` の `Mamela.AptRepo`、K3s の `server_pinned` など）が、`mamela.sum` にない。URL とリソースを示す（評価は何も取得しない） | 版を変えて URL が変わった、`mamela.sum` をコミットし忘れた。`mamela pin <pome-dir>` を実行し、表示と差分を確かめ、宣言と同じコミットにする（[gitops.md](gitops.md)） |
| MAM-EVAL-0602 | `mamela.sum` の形が違う（同じ URL の 2 行、URL の順でない、コメント、空行、CR、別の形の行、https でない URL、リンク、4 MiB 超）。何も評価しない | 手で直さない。git から戻す（`git checkout -- mamela.sum`）か、消して `mamela pin <pome-dir>` で書き直す（すべて取得し直すので、足された sha256 を配布元のものと照合する） |
| MAM-EVAL-0701 | `mamela.require.toml` が読めないか形式違反 | [必須項目](declaration-requirements.md)の schema、名前、キー、ファイルの種類を確認する |
| MAM-EVAL-0702 | 必須の資源、フィールド、ノード上の種類がない | 宣言を戻すか、管理範囲の変更をレビューする |

MAM-EVAL-05xx は、Graph の問題として、`contentFrom` の場所（`/resources/3 (NodeFile web/file/etc/app.conf) spec.contentFrom`）とともに、ほかの問題と一緒に出る（`mamela check --json` の診断も同じ）。MAM-EVAL-0602 は、ビルドの前に `mamela.sum` を読んだところで止める。MAM-EVAL-0601 は、Graph にほかの問題がないときだけ、足りない URL をすべて並べて出す（不正な宣言のために `mamela pin` を勧めない）。

## MAM-PIN — `mamela pin`（`mamela.sum` を書く）

`mamela pin` は、`mamela.sum` を読めないとき（形が違う）は MAM-EVAL-0602 を出し、何も取得しない。以下のどれでも、`mamela.sum` は書かない。

| コード | 意味 | よくある原因と対処 |
|---|---|---|
| MAM-PIN-0101 | 取得できなかった（ネットワーク、HTTP の状態、10 分の時間切れ。リリースのチェックサムファイルを含む） | URL（とそれを作る版）とネットワークを確かめ、もう一度実行する |
| MAM-PIN-0102 | 取得を拒んだ: https でない、http へのリダイレクト、512 MiB を超える | https の URL を宣言する。Mamela は https だけで、512 MiB までしか取得しない（mamelet も同じ） |
| MAM-PIN-0103 | GitHub のリリースの asset が、GitHub の示す digest またはリリースのチェックサムファイルと違う。digest とチェックサムファイルが食い違う。チェックサムファイルが同じ asset を違う sha256 で 2 回挙げる。またはリリースがその asset を持たない | 固定しない。取得した物が違うなら、途中（プロキシ、ミラー）で変わった可能性がある。別のネットワークで実行し直し、理由を確かめる。digest とチェックサムファイルが違うなら、asset の差し替えか公開側の誤り。配布元に確かめる。URL の asset 名を確かめる |
| MAM-PIN-0104 | GitHub の API が、リリースの asset が何かを答えなかった（レート制限、ないリリース） | トークンなしの API は 1 時間に 60 回まで。待って実行し直す。リリース（タグ）があるか確かめる |
| MAM-PIN-0201 | `mamela pin` の実行中に、`mamela.sum` がほかから変わった | もう一度実行する（別の `mamela pin`、エディタ、git checkout が書いた） |
| MAM-PIN-0301 | `--check`・`--verify`: 宣言が要る sha256 が `mamela.sum` にない（評価は MAM-EVAL-0601 になる） | `mamela pin <pome-dir>` を実行して、コミットする |
| MAM-PIN-0302 | `--verify`: URL のバイト列が、固定した sha256 と違う | 公開済みのファイルは変わらないはず。理由（リリースの出し直し、ミラー、改ざん）を確かめる。新しいものを取るなら、その行を消して `mamela pin` を実行し、新しい版と同じくレビューする |

## MAM-CAPS — 宣言ができること（`mamela.caps`、ADR 0021）

| コード | 意味 | 対処 |
|---|---|---|
| MAM-CAPS-0101 | 宣言が、`mamela.caps` に書いていないことをできる（足りない行を出す）。何も plan しない（局所 API の plan も同じ） | 意図した変更なら `mamela caps --write <pome-dir>` で書き直し、`git diff mamela.caps`（宣言が新しくできること）を読んで、宣言と一緒にコミットする。意図していなければ、それに至る宣言を外す |
| MAM-CAPS-0102 | `mamela.caps` が、宣言がもうできないことも挙げている。警告（plan する） | `mamela caps --write <pome-dir>` で狭めてコミットする |
| MAM-CAPS-0103 | `mamela.caps` を読めない（手で直した、順が違う、知らない種類の行、CR、見えない文字、リンク、4 MiB 超）。何も plan しない | 手で直さない。git から戻す（`git checkout -- mamela.caps`）か、`mamela caps --write` で書き直して差分を読む |
| MAM-CAPS-0104 | 宣言に `mamela.caps` がない。案内（今までどおり plan する） | `mamela caps --write <pome-dir>` で書いてコミットする。以後、宣言ができることの変化がレビューに出て、plan が上限を守る |
| MAM-CAPS-0201 | `mamela check --diff <base>`: base を読めない（ディレクトリでも、宣言のあるリポジトリのリビジョンでもない。その時点のツリーに宣言のディレクトリがない。評価できない） | 宣言の元のディレクトリか、git のリビジョン（コミット、ブランチ、タグ）を渡す |
| MAM-CAPS-0202 | `check --same-as` でスタック名、Graph、capability のいずれかが一致しない | Pome 名と作成記録、`eval --json`、`check --diff` の差分を確認する |
| MAM-CAPS-0203 | `check --review` で capability lock が一致しない | `caps --check` で不足や余分な行を確認し、意図した変更かレビューする |
| MAM-CAPS-0204 | `check --review --resource` の対象に操作がない | `caps` のリソース ID を種類と名前を含めて指定する |

## MAM-GRAPH — Graph の形式

| コード | 意味 |
|---|---|
| MAM-GRAPH-0001 | JSON として正しくない（途中で切れた、Graph 以外を出力した、不正な UTF-8） |
| MAM-GRAPH-0002 | `schema` が対応していない値 |
| MAM-GRAPH-0003 | 定義されていないメンバーがある。組み込みの kind のリソースに `after` を書いた（`after` を持てるのはプロバイダーのリソースだけ。マシンの上のものは、もともとマシンを待つ）。Pome の評価でない Graph（DB から読み直したもの、手で書いたもの）に `contentFrom` がある（ファイルは Pome を評価するときに読む）。`contentFrom` を知らない古い `mamela` も、これで断る |
| MAM-GRAPH-0004 | 必要なメンバーがない、または `null`（`NodeFile`・`NodeK3sManifest` では、`content` も `contentFrom` もない） |
| MAM-GRAPH-0005 | 知らない kind。組み込みの kind をプロバイダーのリソースとして書いた。組み込みの `VirtualMachine`（ADR 0006 でなくなった）。マシンはプロバイダーの Pome で宣言する（Proxmox なら `github.com/ieyoukan/mamela-proxmox/pome`）。Mamela の Pome は 0.3.0 を使う |
| MAM-GRAPH-0006 | 文書が大きすぎる |
| MAM-GRAPH-0007 | 値の型が違う（整数でない数値、文字列のところの数値など）。省略できるメンバー（k3s の `server`、mamelet の `version`）に `null` を書いた（書かずに省略する）。プロバイダーの `spec` の `null`、深さ 32 を超える入れ子、2^53 を超える整数 |
| MAM-GRAPH-0008 | 同じメンバーが 2 回ある |
| MAM-GRAPH-0009 | 文書の後にデータが続いている |
| MAM-GRAPH-0010 | リソースが多すぎる |
| MAM-GRAPH-0011 | プロバイダーのリソース（`provider` を持つリソース）が `mamela-graph/v1` の文書にある（v2 が要る） |

## MAM-GRAPH — Graph の意味

| コード | 意味 |
|---|---|
| MAM-GRAPH-0101 | 名前が正しくない（プロバイダーのリソースの kind・provider・name の形） |
| MAM-GRAPH-0102 | 同じリソースが 2 回宣言されている |
| MAM-GRAPH-0103 | 参照している node が Graph にない（プロバイダーのリソースとして宣言されていない）。k3s の agent の server が、k3s の server として宣言されていない。`after` の参照（`"Kind name"`）が、同じ Graph のプロバイダーのリソースではない（宣言していない、組み込みの kind のリソース、書き間違い）。**プロバイダーが動いたあと（plan の観測の前）**: 同じ名前のマシンが 2 台ある（どのリソースか示す）、node が machine（マニフェストで `node: true` の kind）ではないリソースを指している。同じ名前でも、machine と disk のように kind が違えば、machine だけが node になる |
| MAM-GRAPH-0104 | 名前が `<node>/<package>` などの形と合わない |
| MAM-GRAPH-0105 | 廃止（ADR 0006）。値が範囲外（組み込みの VirtualMachine の vCPU・メモリ・ディスク）。マシンの大きさの上限は site の予算（MAM-SITE-0305）が決める |
| MAM-GRAPH-0106 | 値が正しくない（パッケージ名、サービス名、`Present` 以外の状態、k3s の版・sha256・役割、k3s の server の空の `server`、マシンの `spec.network`、`NodeFile`・`NodeK3sManifest` の spec に `content` と `contentFrom` の両方、`NodeFile` の `check` が mamelet の検査の名前〔今は `nginx`〕でない、同じサービスが `restart` と `reload` の両方にある）。`spec.network` が、`mode`・`address`・`gateway`・`dns` だけを持つオブジェクトでない（文字列・配列・未知のメンバー・型違い）ものも、これで拒否する |
| MAM-GRAPH-0107 | 同じ固定アドレスが複数のマシンに宣言されている（マシンの `spec.network.address`） |
| MAM-GRAPH-0108 | `after` の依存が循環している（自分自身を待つものも含む。ADR 0007）。循環に入るリソースごとに、そのリソースから一周する経路（`Thing a -> Thing b -> Thing a`）を示して報告する。経路の中の依存を 1 つ外す |
| MAM-GRAPH-0109 | 文字列が、見たとおりのものとして表示されない文字を含む。C0・DEL・C1 の制御文字（k3s の manifest の内容と provider の `spec` の文字列は、改行 `\n` とタブ `\t` だけ許す。復帰 `\r`、ESC、ベルを含む）、bidi 制御（U+202A–202E、U+2066–2069、U+200E/F、U+061C）、ゼロ幅文字（U+200B–200D、U+2060、U+FEFF）、U+2028/2029、タグ文字、UTF-8 でないバイト。plan の表示を偽装できるので（k3s は manifest を cluster-admin で適用する）、何がどこ（行・列、`spec` では JSON pointer）にあるかを示して拒否する。manifest は LF の改行で書き、YAML に必要な文字はエスケープ（`"\u202e"`）で書く |
| MAM-GRAPH-0110 | 同じものへの宣言が矛盾している。同じ node の同じ unit（`nginx` と `nginx.service` は同じ）を、`enabled`・`running` を変えて 2 回宣言した。k3s を宣言した（`NodeK3s`）node で、k3s の service を `running=false` にした。同じ node の 2 つの `NodeAptRepo` が、同じ URI と suite を持つ（apt は 1 つのソースに 2 つの鍵を認めない）。同じ node で、`NodeFile`・`NodeArtifact` の path が宣言した `NodeUser` の home の中にある（home はそのユーザーのもので、root が置いたものを置き換えられる）、home がほかのユーザーの home の中（外）にある、home がファイルの path かその下にある。宣言を 1 つにするか、同じにする（home の中のものは、`/etc/<app>` や `/srv/<app>` など home の外に置く）。既存の k3s クラスタ（`NodeK3sExisting`）のメンバーのノードで、k3s か k3s-agent の service を宣言した（`NodeService`）、または `NodeFile`・`NodeArtifact` の `restart`・`reload` に挙げた（版上げの順番と健全さの確認を通らずに k3s を再起動し、1 回の apply で server を全部再起動しうる。ADR 0019）。k3s を外し、k3s の設定の変更は人が 1 台ずつ行う |
| MAM-GRAPH-0111 | provider の資源を、宣言の Pome のどれも提供しない provider の名前で宣言した（`providers.Provider("...")` の綴りの誤り）、またはその provider の種類でない種類を宣言した（別の provider の Pome に開いた provider を渡した）。`mamela eval` と `mamela check` が、plan の前にネットワークなしで断る。Pome の manifest の名前で `providers.Provider` を開き、各 provider の Pome には、その provider のために開いたものを渡す |
| MAM-GRAPH-0112 | main が `nodes.Nodes(nodes, kinds)` でロールの Pome に渡したもの（Graph の `grants`、Mamela Pome 0.6.0。ADR 0022）の外にある。その grant を通して宣言したリソースの kind が `kinds` にない、node が `nodes` にない、Graph にない（またはマシンの上のものでない）。grant がマシンの kind（`NodePackage`・`NodeFile` など。`nodes.Machine` で宣言するもの）を渡している。Mamela Pome は評価のときに同じことを defect にするので、ふつうは起きない（Pome の取り違え・手で書いた Graph）。main の `nodes.Nodes` に要る node・kind を書くか、Pome がなぜそれを宣言するかを確かめる。知らない kind は MAM-GRAPH-0005、宣言していない node は MAM-GRAPH-0103

## MAM-GRAPH — 警告（拒否ではない）

宣言として正しいが、意図とは違いそうなもの。plan の、そのリソースの `warnings` に出る。plan の状態も操作も変えない。

| コード | 意味 |
|---|---|
| MAM-GRAPH-0201 | k3s の agent の版が、その server の版より新しい（Kubernetes は API server より新しい kubelet を支えない）。server の版を先に宣言する（版上げは server が先） |
| MAM-GRAPH-0202 | k3s を宣言したのに、その service（`NodeService`、名前は `k3s`）を宣言していない。バイナリは入るが、起動も維持もされず、plan は in sync になる。同じノードの `with m = nodes.Machine(node)` で `Mamela.running(m, "k3s")` を足す |
| MAM-GRAPH-0203 | `NodeFile` の内容が秘密に見える（PEM・OpenSSH・PGP の秘密鍵、GitHub・Slack のトークン、AWS のアクセスキー）。宣言、plan（PR のコメント）、Control Plane の DB、ノードの revision に平文で残る。秘密は宣言に書かない（秘密の扱いは監査 A4 で後に入る）。`password=` のような語だけでは警告しない |
| MAM-GRAPH-0204 | `NodeFile` の `restart`（または `reload`）に、その node で宣言していないサービスがある。動いていれば再起動される（active なら reload される）が、名前の誤りかもしれない。`m.unit(name)` で名指したサービスを、`m.service`（`Mamela.running`）で宣言するか、名前を確かめる |
| MAM-GRAPH-0205 | 予約（linux 拡張の警告） |
| MAM-GRAPH-0206 | `NodeUser` の `groups` に、メンバーが root になれるグループ（`sudo`、`admin`、`wheel`、`docker`、`lxd`、`incus-admin`、`libvirt`、`disk`、`shadow`、`root`）がある。そのユーザーは、そのノードで root になれる。ノードを管理するユーザーにだけ宣言する。Mamela はグループから外さないので、宣言から消しても権限は残る |
| MAM-GRAPH-0207〜0214 | 予約（linux 拡張の警告。NodeAptRepo が使う） |
| MAM-GRAPH-0215 | `NodeArtifact` の `restart` に、その node で宣言していないサービスがある。動いていれば再起動されるが、名前の誤りかもしれない。`m.unit(name)` で名指したサービスを、`m.service`（`Mamela.running`）で宣言するか、名前を確かめる |
| MAM-GRAPH-0216〜0219 | 予約（linux 拡張の警告。NodeArtifact） |
| MAM-GRAPH-0220 | 既存の k3s クラスタ（`NodeK3sExisting`、ADR 0019）の server が 1 台か 2 台。版上げは server を 1 台ずつ再起動するので、1 台ならその間 API が止まり、2 台なら etcd が quorum を失う（2 台中 2 台が要る）。HA なら server を 3 台（か 5 台）宣言する。実際にもっとあるなら全部宣言する（server の版上げは、etcd のメンバーを宣言した server と照合する） |

## MAM-POL — ポリシーの判定

| コード | 判定 | 意味 |
|---|---|---|
| MAM-POL-0101 | Auto | `autoStartServices` にあるサービスの起動（ドリフト修復） |
| MAM-POL-0102 | Auto | プロバイダーの変更で、host のカタログが分類した効果がすべて policy の `autoProviderEffects` にある |
| MAM-POL-0103 | Auto | plan に表示したサービスの自動修復設定を apply で有効化・解除する。plan 自体は許可を配らない |
| MAM-POL-0201 | — | 廃止（ADR 0006）。VM の作成（組み込みの VirtualMachine）。今はプロバイダーの変更（MAM-POL-0102、0208、0209） |
| MAM-POL-0202 | — | 廃止（ADR 0006）。VM の CPU / メモリの変更 |
| MAM-POL-0203 | — | 廃止（ADR 0006）。ディスクの拡張 |
| MAM-POL-0204 | ApprovalRequired | パッケージの導入（maintainer script が root で動く） |
| MAM-POL-0205 | ApprovalRequired | サービスの有効化 |
| MAM-POL-0206 | ApprovalRequired | サービスの起動（自動起動が許可されていない） |
| MAM-POL-0207 | ApprovalRequired | サービスの停止・無効化 |
| MAM-POL-0208 | ApprovalRequired | プロバイダーの変更に、host のカタログが知らない呼び出しの要求がある（要求をレビューする） |
| MAM-POL-0210 | ApprovalRequired | k3s（Kubernetes）の導入。GitHub から取得し sha256 で固定したバイナリを、root で動かす |
| MAM-POL-0212 | ApprovalRequired | 動いている k3s の版上げ。バイナリ（sha256 で固定）を置き換え、そのノードの k3s を再起動する。server の再起動中は API が使えず、agent の再起動中はそのノードが Ready でない |
| MAM-POL-0213 | ApprovalRequired | k3s の自動適用ディレクトリへのマニフェストの書き込み。k3s は cluster-admin の権限で適用し、変わるたびにまた適用する。plan に全文が出る。承認は Control Plane のホストの `mamela approve` だけ（MAM-API-0201） |
| MAM-POL-0214 | ApprovalRequired | Kubernetes のノードを、クラスタから消す（Ready なら先に drain する）。宣言に無いノードだけ。削除なので、承認は Control Plane のホストだけが行う（`mamela approve`） |
| MAM-POL-0215 | ApprovalRequired | mamelet 自身を、宣言した sha256 の binary（Control Plane が配る）に置き換えて再起動する。前の binary は残し、新しいものが報告しなければ戻る。ノードは 1 台ずつ |
| MAM-POL-0216 | ApprovalRequired | 既存の k3s クラスタ（ADR 0019）のメンバーの版上げ（`k3s.upgrade-existing`）。`/usr/local/bin/k3s` を sha256 で固定した版に置き換え（置き換えたものは `/usr/local/bin/k3s.mamela-previous` に残す）、k3s の unit を再起動する。Pod は動き続ける（`KillMode=process` で containerd とコンテナは止まらない）が、ノードはしばらく Ready でなく、server では API server と etcd のメンバーが再起動する。server は先に etcd のスナップショットを取る。token、config.yaml、unit は書かない。時間内に健全にならなければ、クラスタの版上げは止まる（MAM-PLAN-0207）。戻す（前のバイナリでもう一度再起動する）のは、このノードが問題で、ほかの etcd のメンバーが直前に全員 healthy なときだけ。削除を含まないので、push 同期でも承認されうる |
| MAM-POL-0217 | ApprovalRequired | 既存の k3s のメンバーの CLI のリンク（`k3s.links-existing`、`NodeK3sExistingLinks`、ADR 0019 の追記）。宣言した `/usr/local/bin/kubectl`・`crictl`・`ctr` のうち、ないもの・`k3s` 以外を指すシンボリックリンクを、`k3s` へのリンクにする。ないパスは `symlink` で作り（何も置き換えない）、リンクは隣に作った新しいリンクの rename で置き換える。どれも plan が見たときのままのときだけ。通常のファイル・ディレクトリは置き換えない。リンクが指していた写しは消さない。何も再起動しないが、ノードで使う `kubectl` などの版が変わる |
| MAM-POL-0220 | ApprovalRequired | `linux.write-file`（`NodeFile`）。root としてファイルを、plan のとおりの内容・mode・owner で書き、挙げたサービスを（動いていれば）再起動する。plan に全文が出る。`check` があれば、同じ検査の同じノードのファイルを書いたあとに mamelet の固定の検査（`nginx -t`）を一度走らせ、失敗すればそれらを元に戻し、何も reload も再起動もしない。`reload` のサービスは、active なときだけ reload する（plan の `check:` と `reload:` の行） |
| MAM-POL-0221 | ApprovalRequired | `linux.create-user`（`NodeUser`）。ユーザーを作る（`useradd`。plan のとおりの shell・home・uid と、ユーザーの名前のグループ）。宣言したグループに入れ、SSH の公開鍵を書く。そのユーザーは、その鍵でログインでき、グループが許すことができる |
| MAM-POL-0222 | ApprovalRequired | `linux.change-user`（`NodeUser`）。あるユーザーを、宣言したグループに入れ（`usermod --append`。外さない）、宣言した shell にし、`authorized_keys` を宣言した鍵だけにする。plan が、足す鍵と外す鍵を fingerprint で示す |
| MAM-POL-0223 | ApprovalRequired | `linux.add-apt-repo`（`NodeAptRepo`）。root として APT のソースとその鍵（sha256 で固定）を置き、`apt-get update` を走らせる。そのソースのパッケージは、システムのパッケージを置き換えうる（apt は版の高いものを入れる）し、maintainer script は root で動く。plan にソースのファイルの全文が出る。そのパッケージを入れるには、origin を policy の `allowedAptOrigins` と mamelet の `allowedOrigins` に足す |
| MAM-POL-0224 | — | 予約（linux 拡張の操作。NodeAptRepo） |
| MAM-POL-0225 | ApprovalRequired | `linux.install-artifact`（`NodeArtifact`）。https でダウンロードし、sha256 が plan のものであるときだけ、それ（または `.tar.gz` の 1 つのメンバー）を root として、plan のとおりの mode・owner で置き、挙げたサービスを（動いていれば）再起動する。plan に URL・sha256・メンバーが出る。承認する前に、公開元のリリース（チェックサムファイル）と照らす |
| MAM-POL-0226 | — | 予約（linux 拡張の操作。NodeArtifact） |
| MAM-POL-0227 | ApprovalRequired | `linux.upgrade-packages`（`NodeAptUpgrades`）。ノードに入っているパッケージを、plan が示した版に、root として上げる（`apt-get install --only-upgrade <package>=<version> ...`）。maintainer script が動き、パッケージは自分のサービスを再起動する（ライブラリを使うものは、再起動するまで古いものを使い続ける）。plan に、すべてのパッケージの版（前と後）と origin、変更集合の digest が出る。mamelet は直前にもう一度シミュレーションし、承認した変更集合と同じときだけ上げる。削除を含む変更集合は MAM-POL-0304、policy が許さない origin（宣言の `origins` そのものも含む）は MAM-POL-0305 で拒む。カーネルや libc は再起動のあとで効くが、Mamela は再起動しない |
| MAM-POL-0228 | ApprovalRequired | `linux.pin-packages`（`NodeAptPin`）。パッケージごとの固定版と解除対象を確認する。 |
| MAM-POL-0229 | ApprovalRequired | `linux.exclude-automatic-upgrades`（`NodeUnattendedUpgradeExclusion`）。自動更新の対象外となる接頭辞を確認する。セキュリティ更新も止まる。 |
| MAM-POL-0211 | — | 廃止（ADR 0006）。VM の起動。今はプロバイダーの変更（起動は `late` の変更。provider-authoring.md） |
| MAM-POL-0209 | ApprovalRequired | プロバイダーの変更（効果は host のカタログで分類したもの） |
| MAM-POL-0310 | ApprovalRequired | 宣言から消えた、その宣言が作った物の削除（ADR 0013）。承認は Control Plane のホストの `mamela approve` だけ。`mamela api`（GitHub 側）は断る（MAM-API-0201） |
| MAM-POL-0311 | Denied | 削除の要求に、host のカタログが知らない呼び出しがある。分類できない呼び出しでは削除しない |
| MAM-POL-0312 | Denied | 観測だけ（observe-only）の名前の変更、またはその名前のマシンの上の変更（policy の `observeOnly`、site の `observe_only`）。Mamela は宣言との差を示し、その物にも、その上にも、何も変えない。作成も同じく拒み、削除（ADR 0013）は plan に載せない（残す理由としてこのコードを示す）。ノードの revision には許可を入れない。ほかの理由で拒否される操作は、その理由のまま示す。plan の表示は `[DENIED: observe-only]`、まとめは `N denied (M observe-only)`。mamelacd は失敗とせず、commit の状態を success（held by observe-only）にする。`mamela act` は、引き継ぎの操作のほかを、このコードで断る。plan が期待どおりの差を示したら、Control Plane のホストで、policy のファイルの `observeOnly` か `mamela.site.toml` の `observe_only` から名前を外し、plan し直す |
| MAM-POL-0301 | — | 廃止（ADR 0006）。ディスクの縮小。今はプロバイダーが unsupported とした操作（MAM-POL-0309） |
| MAM-POL-0302 | — | 廃止（ADR 0006）。イメージの変更。今は MAM-POL-0309 |
| MAM-POL-0303 | Denied | Mamela が作っていないリソース（Foreign）の変更。プロバイダーが引き継ぎ（adopt）の明示操作を持つなら、`mamela act` で引き継げる |
| MAM-POL-0304 | Denied | インストールすると他のパッケージが削除される（apt-get -s の変更集合に削除がある）。パッケージを変える拡張の操作（`linux.upgrade-packages`）にも、核が同じ規則で先に判定する |
| MAM-POL-0305 | Denied | 許可していない APT origin（policy の `allowedAptOrigins`。既定は `Ubuntu:`）からのパッケージ。1 つの版が複数の origin にあれば（Debian の point release のあとのセキュリティ更新は `Debian:13.6/stable` と `Debian-Security:13/stable-security` の両方）、そのすべてを許していなければならない。パッケージを変える拡張の操作（`linux.upgrade-packages`）にも、核が同じ規則で先に判定する。`NodeAptUpgrades` は、宣言の `origins` も policy が許していなければならない（`Debian-Security:` を宣言し、policy が `Debian-Security:13/` だけを許すなら拒む） |
| MAM-POL-0306 | Denied | プロバイダーの変更に、host のカタログが「データを失いうる」とする要求がある。データを失う操作（削除など）は、plan ではなくプロバイダーの明示操作（`mamela act`）でだけ行う |
| MAM-POL-0308 | Denied | Control Plane が自分の動くホスト（site の `controlplane.host`）を変える操作（ADR 0003）。`mamela act` も同じ理由で拒む |
| MAM-POL-0309 | Denied | プロバイダーが実行しない変更（マニフェストで unsupported とした操作。ディスクの縮小、イメージやネットワークの変更など）。差分は表示し、理由を示す |
| MAM-POL-0307 | — | 廃止（ADR 0006）。VM のネットワークの変更。今は MAM-POL-0309 |
| MAM-POL-0399 | Denied | ポリシーが知らない操作 |

## MAM-PLAN — 計画の状態

| コード | 意味 |
|---|---|
| MAM-PLAN-0101 | マシンがまだないので待つ |
| MAM-PLAN-0102 | マシンが Foreign なので、その上の設定はしない。プロバイダーが引き継ぎの明示操作を持つなら `mamela act` |
| MAM-PLAN-0103 | Agent からのパッケージの報告を待つ |
| MAM-PLAN-0104 | Agent からのサービスの報告を待つ |
| MAM-PLAN-0105 | mamelet が、インストールで何が変わるか（apt-get -s）を報告するのを待つ |
| MAM-PLAN-0106 | サービスの unit がまだない（それを入れるパッケージや k3s が入っていない）ので待つ |
| MAM-PLAN-0108 | mamelet からの k3s の報告を待つ |
| MAM-PLAN-0109 | k3s の agent が、server のアドレスの報告を待つ |
| MAM-PLAN-0110 | マシンが初回起動に十分な時間（15 分）を超えて動いているのに、mamelet が、宣言したものを何も報告していない（何か 1 つでも報告していれば、新しく宣言したものは次の poll を待つだけで、これにはならない）。Mamela が引き継いだ（作っていない）マシンで、mamelet をまだ入れていない（Control Plane のホストで `mamela controlplane enroll` が書くスクリプトを、そのマシンで root で実行する）。または、起動で止まっている（緊急モードなど）か、Control Plane に届かない。コンソールを確かめ、プロバイダーの明示操作で再起動する（`mamela act`。Proxmox なら `reboot-vm`、応答しなければ `reset-vm`） |
| MAM-PLAN-0111 | マシンが止まっているので、その上のリソースは起動を待つ |
| MAM-PLAN-0112 | k3s の agent のサービスは、server の k3s が動くまで起動しない（agent の起動は server を待ち、mamelet を止めてしまう） |
| MAM-PLAN-0113 | プロバイダーのリソースが、`after` の依存先を待つ（ADR 0007）。依存先がまだない、Mamela のものと確かめられない（Foreign）、または作成が途中で止まっている（もう一度 apply すると終わる）。プロバイダーには、このリソースの diff を求めない。依存先を作る plan を apply してから、もう一度 plan する。依存先が Foreign のままなら待ち続けるので、依存先の理由（MAM-POL-0303 など）を見る |
| MAM-PLAN-0114 | プロバイダーのリソースが存在し、引き継ぐ対象（`adoptable`）である。`mamela import terraform` で取り込んだもの、宣言が IDs（VMID など）で名指ししたもの（kit の `Adopter`）、またはプロバイダーが以前 Mamela の作ったものと認めたもの。人が引き継ぐまで、Mamela は何も変えない（ADR 0009）。引き継いだあとに要る変更（プロバイダーのプレビュー）を、差分として示す（`update-vm (once adopted): ...`）。注記は、何も変わらないなら「nothing would change once adopted: it matches the declaration」、変わるなら「once adopted, Mamela would: ...」と言う。プレビューは承認も送信もされない | プロバイダーの引き継ぎ操作を `mamela act --confirm <name> <adopt-op> "<ID>" <pome-dir>` で行う。そのあと plan すると、宣言との差分が変更として出る（それぞれ承認する） |
| MAM-PLAN-0115 | k3s の版上げは、全 Kubernetes ノードが Ready のあいだだけ進む。Ready でないノードがある、または server がノードを報告していない（server の k3s を調べる） |
| MAM-PLAN-0116 | k3s の版上げの順番待ち。server が先、agent は名前の順に 1 台ずつ（agent は server より新しい版にしない） |
| MAM-PLAN-0117 | mamelet からの k3s のマニフェストの報告を待つ |
| MAM-PLAN-0118 | k3s のノードのマシンを再起動する変更（仕様の変更での再起動など）は、クラスタのマシンを 1 台ずつ、agent が先（agent は名前の順）、server が最後に行う。先のマシンの再起動が済むまで待つ。全 Kubernetes ノードが Ready でなければ MAM-PLAN-0115 |
| MAM-PLAN-0119 | ノードの mamelet が、どの版で動いているかを報告していない。更新の仕組みより前の mamelet は報告しない。一度だけ手で置き換える（[mamelet の更新](mamelet-update.md)） |
| MAM-PLAN-0120 | mamelet の更新は 1 台ずつ、名前の順。前のノードが宣言した版で動くまで待つ。前のノードの更新が失敗したなら、それが先に直す |
| MAM-PLAN-0122 | ノードの mamelet が、その拡張（`linux` など、汎用の通信の形の拡張）を受け取らない（Blocked）。報告の `extensions` に拡張がない、または古い版だけ（mamelet が拡張より古い。`linux` は 0.10.0 から）か、revision の拡張の部分を断った（報告の `extRefused`。理由が出る）。Control Plane は、受け取らないノードの revision に拡張の部分を入れない（古い mamelet が revision 全体を断らないように）ので、承認しても何も起きない。先に mamelet を更新する（[mamelet の更新](mamelet-update.md)。Control Plane が先、mamelet があと）。部分を断った理由が、読めないこと（知らない拡張・メンバー）でなく、読んだうえでの値や数なら、hint は更新でなく、理由が言うものを直すことを言う（どちらでもなければ Control Plane と mamelet の版の違い）。いまの mamelet は受け取るが、宣言の `NodeMamelet` が拡張より古いラベルの版（`0.9.3` など）を置く（戻す）ときも、これ。0.10.0 以降を宣言するか、拡張の資源をそのノードから外す |
| MAM-PLAN-0123 | ノードの mamelet が拡張（`linux` など）を受け取らないが、同じ plan がそのノードの mamelet を更新する（`NodeMamelet` が change か、前のノードの更新を待つ MAM-PLAN-0120）ので、拡張の資源はその更新を待つ（Waiting。[mamelet の更新](mamelet-update.md)の手順どおりに、更新と拡張の資源を一度に宣言したとき）。更新を apply すると、次の plan で拡張の資源が計画される。宣言した版のラベルが拡張の版より古い更新（`0.9.3` など）や、保護されたノードの更新（拒否される）は、拡張を持ってこないので MAM-PLAN-0122 の Blocked のまま |
| MAM-PLAN-0124 | 既存の k3s クラスタ（ADR 0019）のメンバーの版上げの順番待ち（Waiting）。server が先に 1 台ずつ、そのあと agent が 1 台ずつ、それぞれ**宣言した順**（`K3s.Existing` の `servers`・`agents` に書いた順。`spec.order`、K3s 0.3.0 から。ADR 0022）。順を書かない宣言（K3s 0.2）は名前の順で、注記がそう言い、hint が K3s 0.3.0 を勧める。前のメンバーが宣言した版で動くまで待つ。注記は順番の全体を示し、版上げの変更の diff（`order`）にも出る。メンバーのどれかを mamelet がまだ報告していない（新しく）ときも、クラスタのどのメンバーも上げない。マシンの再起動（プロバイダーの変更）も、クラスタの中で 1 台ずつ（agent が先、server が最後。それぞれ同じ順）。この plan がクラスタのどれかのメンバーのマシンを再起動するあいだ、k3s の版上げは待つ（同じ plan に入らない） |
| MAM-PLAN-0125 | 既存の k3s クラスタの版上げ（またはメンバーのマシンの再起動）は、クラスタが健全なあいだだけ進む（Waiting）。全メンバーの Kubernetes ノードが、どの server から見ても Ready であること。server を上げるときは、どの server から見ても etcd のメンバーが名前で宣言した server とちょうど同じで（`<ノード名>-<16 進 8 桁>`）、learner がなく、全員 healthy であること（healthy: ローカルのメンバーは etcd の `/health` が true、どのメンバーも gRPC の Status が leader を言い、errors がなく、ローカルのメンバーと同じ leader に従う。ADR 0019 の 3）。server がノードや etcd を報告していない（mamelet 0.12.0 は k3s の etcd を読めない。0.12.1 以降に更新する）、またはメンバーの版上げが途中（mamelet が終えていない）のときも待つ。メンバーのマシンの再起動も、クラスタのどれかのメンバーに版上げの記録（途中・失敗）があるあいだは待つ |
| MAM-PLAN-0126 | mamelet からの、既存の k3s のメンバーの報告を待つ |
| MAM-PLAN-0127 | 情報。既存の k3s のメンバーで動いているもの: unit（`k3s.service` など。install スクリプトのものか、mamelet のものか、手で書いたものか。判定はしない）とそのモード、バイナリの版と sha256、動いているか、join URL、cluster-init、Kubernetes ノードの Ready と版、server では etcd の healthy なメンバーの数、残した前のバイナリ。token とアドレスは出さない。状態も操作も変えない |
| MAM-PLAN-0128 | 既存の k3s のメンバーの CLI のリンク（`NodeK3sExistingLinks`）の変更が、そのメンバーが宣言の版で動くのを待つ（Waiting）。版上げが計画された・順番や健全さを待つ・止まっている・途中のあいだは、リンクを変えない（版上げとリンクは同じ plan に入らない）。メンバーの plan（`<node>/k3s`）が、何を待つかを言う |
| MAM-PLAN-0140 | mamelet からのファイル（`NodeFile`）の報告を待つ。宣言を変えた直後に、所有者・グループがあるかの報告を待つときもこれ |
| MAM-PLAN-0141 | `NodeFile` の owner または group が、そのノードにない（Blocked）。それを作るパッケージを宣言するか、`NodeUser` で宣言するか、ある owner（root など）にする。同じ宣言の `NodeUser` が作るユーザー（とその名前のグループ）や、同じノードにまだ入っていない `NodePackage` があるときは、MAM-PLAN-0143 の待ちになる |
| MAM-PLAN-0142 | サービスの起動が、そのサービスを `restart` に挙げた `NodeFile` が書かれるのを待つ（設定を置いてから起動する） |
| MAM-PLAN-0143 | `NodeFile` の owner または group を、同じ宣言の `NodeUser` が作る（ユーザーと、その名前のグループ）ので、それを待つ。または、同じノードに宣言した `NodePackage` がまだ入っておらず、それが作るかもしれない（`prometheus` パッケージが `prometheus` ユーザーを作るように。`NodeUser` のグループの MAM-PLAN-0147 と同じ）ので待つ。パッケージが入ってもないなら MAM-PLAN-0141 |
| MAM-PLAN-0144 | 警告（`NodeFile`、`NodeArtifact`）。書くファイルの上のディレクトリを、root とファイルの所有者のほかのユーザーが変えられる（そのユーザーのディレクトリ、グループか誰でも書けるディレクトリ。mamelet が上のディレクトリの mode と所有者を報告する）。そのユーザーは、Mamela が置いたものを置き換えたり、先に別のものを置いたりできる。root だけが変えられるディレクトリの下（`/etc/<app>`、`/opt/<app>`）に置くか、手でディレクトリを root のものにする（`chown root:root`、`chmod go-w`）。plan の状態も操作も変えない |
| MAM-PLAN-0145 | mamelet からのユーザー（`NodeUser`）の報告を待つ。宣言を変えた直後に、グループ・shell・uid・SSH の鍵の報告を待つときもこれ |
| MAM-PLAN-0146 | ノードのユーザーが、Mamela が変えないところで宣言と違う、または作れない（Blocked）。uid が宣言と違う（Mamela は uid を変えない。ファイルは古い uid のまま残る）、home が宣言と違う（home を動かさない）、uid が 0（root は扱わない）、作るときに宣言した uid をほかのユーザーが持っている、ユーザーの名前のグループがすでにある（`useradd` はその名前のグループを作る）、作るときの home（`/home/<name>` や宣言した `home`）にすでに何かある（ほかのユーザーのディレクトリなど。`useradd --create-home` はあるディレクトリをそのまま home にし、警告するだけで所有者を変えない。mamelet も作らずに断る）、作るときの home の上のディレクトリを root 以外のユーザーが変えられる（そのユーザーが、`useradd` の前に自分のディレクトリかリンクを home に置ける。手でそのディレクトリを `root:root`・`go-w` にするか、ほかの home を宣言する）。宣言を合わせるか、`uid`・`home` を省く（作るときにだけ使う）。home がすでにあるときは、別の home を宣言するか、要らなければ手でそのディレクトリを消す・動かす |
| MAM-PLAN-0147 | ユーザーの `groups` のグループ、または shell が、ノードにない。同じノードの `NodePackage` がまだ入っていなければ、それが作るかもしれないので待つ（Waiting。`docker-ce` が `docker` を作るように）。そうでなければ Blocked。作るパッケージを宣言するか、手で作るか、shell を変える |
| MAM-PLAN-0148 | 警告。ノードのユーザーに、宣言にないものがある。宣言にない補助グループ（Mamela はグループから外さないので残る）、宣言の `system` と違うこと（uid が 1000 未満かで判断する。作るときにだけ使うので変えない）。plan の状態も操作も変えない |
| MAM-PLAN-0149 | 警告。`authorized_keys` から鍵（または Mamela が鍵として読まない行）を外す。mamelet は 1 つのファイルの鍵を 65 個まで（同じ鍵は 1 度）報告し、残りは数だけを報告する（plan は「N more keys」と示す）。その鍵でのログインは、apply のあとできなくなる。残る鍵でログインできること（ほかの入り口があること）を確かめてから承認する |
| MAM-PLAN-0150 | mamelet からの APT のソース（`NodeAptRepo`）の報告を待つ。宣言の URI と suite について、mamelet がまだ報告していないとき（宣言を変えた直後。ほかの宣言の URI の報告は使わない）もこれ |
| MAM-PLAN-0151 | パッケージ（`NodePackage`）の導入が、同じノードの `NodeAptRepo` が置かれ、apt がそれを読むのを待つ。パッケージがそのソースから来るかもしれないため。ソースを足す plan を apply すると、次の plan が導入を示す。待たせるのは、ソースの plan がファイルを書く（apt-get update をやり直すだけではない change）か、ソースが待つ（報告、mamelet の更新、観測の場所 MAM-PLAN-0219）あいだ。Blocked のソース（衝突、リンク、読めない報告）は、パッケージを待たせない（自分の問題を示す）。ファイルは揃っているが apt が読めないソース（MAM-PLAN-0152。存在しない suite、一度失敗した update、証明書がまだない https のソース）は、apt が見つけられないパッケージ（`Unable to locate package` など）だけを待たせる。そのソースにあるかもしれないからで、Blocked にすると update をやり直す plan を mamelacd の `sync = "push"` が承認しない。すべてのソースを読んでも見つからなければ MAM-PLAN-0202。`ca-certificates` は、どのソースも待たせない（mamelet は鍵をノードの証明書で https から取得し、証明書のないノードはそれを入れるまでソースを足せない） |
| MAM-PLAN-0152 | `NodeAptRepo` のファイルは揃っているが、apt がまだそのソースを読んでいない（`/var/lib/apt/lists` にリリースファイルがない）。apt-get update が失敗したか、まだ走っていない。承認した plan をもう一度 apply するか、この plan を承認すると、update をやり直す。前の試みが失敗していれば、その理由（apt がこのソースについて言ったこと）をメッセージに示す（その grant が revision にあるあいだ）。`apt-get update` は取得に失敗しても 0 で終わるので、mamelet は、apt がこのソースを読んだかを見て、読めていなければ失敗として記録する |
| MAM-PLAN-0153 | ノードのほかのソースのファイルが、`NodeAptRepo` と同じ URI と suite を持つ（Blocked）。apt は 1 つのソースに 2 つの鍵（`Signed-By`）を認めず、すべてのソースを読まなくなる。そのファイルを手で消すか、宣言しない |
| MAM-PLAN-0154 | 予約（linux 拡張。NodeAptRepo） |
| MAM-PLAN-0155 | mamelet からの `NodeArtifact` の報告を待つ。宣言を変えた直後に、所有者・グループがあるかの報告を待つときもこれ |
| MAM-PLAN-0156 | `NodeArtifact` の owner または group が、そのノードにない（Blocked）。それを作るパッケージを宣言するか、`NodeUser` で宣言するか、ある owner（root など）にする |
| MAM-PLAN-0157 | サービスの起動が、そのサービスを `restart` に挙げた `NodeArtifact` が置かれるのを待つ（バイナリを置いてから起動する） |
| MAM-PLAN-0158 | `NodeArtifact` の owner または group を、同じ宣言の別のリソース（NodeUser）が作るので、それを待つ。または、同じノードに宣言した `NodePackage` がまだ入っておらず、それが作るかもしれないので待つ（MAM-PLAN-0143 と同じ） |
| MAM-PLAN-0159 | `NodeArtifact` の path にあるファイルは、Mamela が置いたものではない（ほかの方法で置いた、または置いたあとで変わった。mamelet の記録の sha256 と違う）。承認すると、ダウンロードしたもので置き換える。承認する前に、ノードに何があるかを確かめる（change の注記）。mamelet が置いたものの記録を読めなかったとき（壊れたとき）は、それを状態ディレクトリに `linux-artifacts.json.corrupt` として除けておき（新しい記録で上書きしない）、除けたものがある間はそれを報告し、注記もそう言う（Mamela が前に置いたものかもしれない） |
| MAM-PLAN-0165 | mamelet からの、ノードの保留中の更新（`NodeAptUpgrades`）の報告を待つ。宣言の `origins` について、mamelet がまだ計算していないとき（宣言を変えた直後。ほかの宣言の origin の報告は使わない）もこれ |
| MAM-PLAN-0166 | ノードのパッケージの一覧（APT の lists）が古い（12 時間を超える）のに、読み直せない（Blocked）。mamelet の `apt-get update` が失敗した（メッセージに、その時刻と apt の言葉の抜粋を示す。ネットワーク、プロキシ、DNS、なくなったソース、鍵の変わったソース）か、Mamela が変えないマシン（observe-only、Control Plane のホスト）で、mamelet が読み直さない。古い一覧から「保留中の更新はない」とは言わない。apt の言うことをノードで直すか、手で `apt-get update` する。mamelet は 1 時間ごとに試す |
| MAM-PLAN-0167 | ノードのパッケージの一覧が古い（12 時間を超える）か、ない。mamelet が次の周で自分で読み直す（`apt-get update`。apt-daily と同じ）のを待つ（Waiting）。読み直せなければ MAM-PLAN-0166 になる |
| MAM-PLAN-0168 | 情報。plan が使ったパッケージの一覧の古さ（mamelet の最後の `apt-get update`、または apt の最も新しいリリースファイルの時刻）。in sync と change の両方に付く。mamelet の最後の `apt-get update` が、あるソースを読めなかったときと、前に承認した更新が終わらなかったとき（途中まで上がったものは残り、この plan が残りを示す）も、ここで言う。状態も操作も変えない |
| MAM-PLAN-0169 | 警告。ノードが再起動を求めている（`/run/reboot-required`。新しいカーネルや libc のパッケージが書く。`/run/reboot-required.pkgs` のパッケージも示す）。更新はそのあとで効く。Mamela は再起動しない。都合のよいときに、プロバイダーの明示操作（`mamela act`）で再起動する。状態も操作も変えない |
| MAM-PLAN-0121 | k3s のバイナリは宣言した sha256 のもので、動いてもいるのに、Kubernetes のノードが報告する版が、宣言の `version` と違う（kubelet が `v1.37.2` と、k3s の revision なしで報告しても、`v1.37.2+k3s1` とは同じ版として扱う）。再起動した直後で、ノードがまだ新しい版を報告していないだけなら、少し待って plan し直すと消える。消えないなら、宣言の version と sha256 が別のリリースのもの（version だけ上げて sha256 を忘れた、など）。version のバイナリの sha256（リリースの `sha256sum-<arch>.txt`）に直す。報告が古い、k3s が止まっている、ノードの名前が宣言と違うときは、判断しない |
| MAM-PLAN-0130 | ノードの mamelet が、Control Plane の revision を拒否している（Blocked）。理由は mamelet の報告のとおり。未知のメンバー（mamelet が Control Plane より古い。[mamelet の更新](mamelet-update.md)の限界）、serial の巻き戻し（Control Plane の DB を古い写しから戻した。最新の DB に戻す）、時計のずれ（ノードの時計を直す）、署名や宛先の不一致（ノードの設定）、revision の内容が不正（宣言の名前や値）。許可は revision で届くので、拒否されているあいだは、承認しても何も届かない。同じノードで同期している（in sync）ものは、そのまま。Control Plane のログにも、拒否の始まりと終わりが出る |
| MAM-PLAN-0107 | プロバイダーがそのリソースを観測していない（Blocked。宣言の Pome で plan すると観測する） |
| MAM-PLAN-0201 | 観測が古いので判断しない（Blocked） |
| MAM-PLAN-0202 | mamelet がパッケージを観測・シミュレーションできない（Blocked。例: apt source にない） |
| MAM-PLAN-0204 | mamelet が k3s を観測できない（Blocked。例: unit が手で変えられた） |
| MAM-PLAN-0205 | mamelet が既存の k3s のメンバーを観測できない、または報告を読めない（Blocked）。mamelet の示す理由をノードで直す。報告の形が読めないなら mamelet を更新する |
| MAM-PLAN-0206 | 既存の k3s のメンバーが、宣言と違う（Blocked）。`/usr/local/bin/k3s` がない、`k3s.service`・`k3s-agent.service` がない、unit のモード（server・agent）が宣言の役割と違う、unit の `--server` か config.yaml の `server` が宣言の join URL と違う（plan はノードの URL を出さない。アドレスでありうる）、agent がどちらにも join URL を書いていない（環境ファイルは token を含みうるので読まない）、server の見る Kubernetes ノードにマシンと同じ名前のものがない、宣言の sha256 のバイナリなのに古いプロセスが動いている（再起動せずに置き換えられた）、etcd のメンバーが名前で宣言した server と違う（server のメンバーがない、2 つある、どの server のでもないメンバーがある。全員 healthy なのに）。メンバーのどれかがこうなら、クラスタのどのメンバーも上げない。Mamela はメンバーの役割・設定を変えないので、宣言かノードを直す |
| MAM-PLAN-0207 | 既存の k3s クラスタのメンバーの版上げが失敗した（Blocked）。このノードが問題なら前のバイナリに戻した。ほかのメンバーが健全でなければ、quorum を守るために戻さず、何も再起動していない（新しい版のまま）。mamelet が途中で止まり、古いプロセスが動いたままか、バイナリを人が置き換えていたときも、何も変えずにこれにする。詳細は記録が言う。失敗の記録がある間（どの版への失敗でも）、クラスタのどのメンバーも上げない。別の版を宣言しても消えない。理由をノードで調べ（`journalctl -u k3s`）、mamelet の状態ディレクトリ（既定 `/var/lib/mamelet`）の `k3s-existing-upgrade.json` を消すとやり直せる。observe-only・保護のノードでは、mamelet が途中の版上げを戻さず（再起動せず）、これにする |
| MAM-PLAN-0208 | 既存の k3s のメンバーの版上げが、版を戻す、または minor を 2 つ以上進める（Blocked）。クラスタ全体で見る: どのメンバーの版より古い、いちばん古いメンバーの minor から 2 つ以上進む、メンバーの版がそろっていないのに、いちばん新しいメンバーの版でない（途中の版上げを先に終える）。Kubernetes は minor を飛ばす版上げも、戻すことも支えない。1 つ上の minor の最新版を先に宣言し、クラスタ全体を上げてから次へ。戻すなら、その版のときの etcd スナップショットから k3s の手順で復旧する |
| MAM-PLAN-0209 | 既存の k3s クラスタのほかのメンバーが observe-only（か保護）なので、このメンバーを上げない（Blocked）。クラスタは全体で上げるので、observe_only からはメンバー全部を一緒に外す |
| MAM-PLAN-0210 | mamelet は、その path にファイルを書かない（Blocked）。path がシンボリックリンク・ディレクトリ・デバイス、または上のディレクトリがリンクかディレクトリでない。Mamela はリンクをたどらない。本当の path を宣言するか、手で置き換える。または、`/usr/local/sbin`・`/usr/local/bin` のファイルで、ノードの `/usr/sbin`・`/usr/bin`・`/sbin`・`/bin` に同じ名前のプログラムがある（root のシェルと systemd のサービスでは、その代わりに動く）。別の名前にするか、`/opt/<app>` に置く |
| MAM-PLAN-0211 | mamelet がファイルを観測できない、またはその報告を Control Plane が読めない（Blocked。mamelet が path を断ったときもこれ）。mamelet の linux の報告が 512 KiB を超えるときは、詳しいことを除いて、それぞれに理由だけを書くので、これになる |
| MAM-PLAN-0212 | mamelet は、そのユーザーの SSH の鍵を書かない（Blocked）。`~/.ssh` か `authorized_keys` か home がシンボリックリンク、home がない、または home がそのユーザーのものでない・`~/.ssh` がそのユーザーか root のものでない（ほかのユーザーの home。mamelet はそこに書かず、chown もしない。手で home を分けるか、そのユーザーのものにする）。Mamela はリンクをたどらない。手でディレクトリに置き換える（home を作る）か、`authorizedKeys` を省く |
| MAM-PLAN-0213 | mamelet がユーザーを観測できない、またはその報告を Control Plane が読めない（Blocked。mamelet がユーザーや home を断ったときもこれ。home が `/etc` の下など）。mamelet の linux の報告が 512 KiB を超えるときは、詳しいことを除いて、それぞれに理由だけを書くので、これになる |
| MAM-PLAN-0214 | mamelet は、`NodeAptRepo` のソースか鍵の path に書かない（Blocked）。path かその上のディレクトリがシンボリックリンク、または path がディレクトリ。`mamela-*` のソースと鍵は Mamela のもので、手で置き換える |
| MAM-PLAN-0215 | mamelet が `NodeAptRepo` を観測できない、またはその報告を Control Plane が読めない（Blocked。mamelet がソースの値を断ったときもこれ）。ノードの APT のソースのファイル（`sources.list`、`sources.list.d` の `.list`・`.sources`）に mamelet が読めないもの（行き先のないリンク、通常のファイルでないもの、1 MiB を超えるもの）があるときもこれ。apt はそれを読むので、mamelet は同じ URI と suite を持つかを確かめられず、判断しない（fail closed）。読める通常のファイルにするか、消す |
| MAM-PLAN-0216 | mamelet は、その path に `NodeArtifact` を置かない（Blocked）。path がシンボリックリンク・ディレクトリ・デバイス、または上のディレクトリがリンクかディレクトリでない。本当の path を宣言するか、手で置き換える。または、MAM-PLAN-0210 と同じく、ノードのパッケージのプログラムと同じ名前を `/usr/local/sbin`・`/usr/local/bin` に置く。別の名前にするか、`/opt/<app>` に置く |
| MAM-PLAN-0217 | mamelet が `NodeArtifact` を観測できない、またはその報告を Control Plane が読めない（Blocked。mamelet が path を断ったときもこれ）。mamelet の linux の報告が 512 KiB を超えるときは、詳しいことを除いて、それぞれに理由だけを書くので、これになる |
| MAM-PLAN-0218 | `NodeFile`・`NodeArtifact` のファイルは宣言どおりだが、書いたあとの `daemon-reload` か `reload`・`restart` のサービスの reload・再起動が終わっていない（失敗した、または途中で mamelet が止まった）。mamelet は、書いたファイルのあとに残っていることを状態ディレクトリに記録し、ファイルが書いたときのままの間、報告する。plan は in sync とせず、もう一度承認を求める（承認すると、mamelet はファイルを書き直さず、残りを行う）。前の試みの結果に理由がある。mamelet がこの記録を読めなかったとき（壊れたとき）は、それを状態ディレクトリに `linux-pending.json.corrupt` として除けておき、そのとき見つけたファイルごとに「終わったか分からない」と報告する。plan は、unit なら `daemon-reload` と、宣言した `restart` を、もう一度承認するよう求める（除けたファイルは、見たあとで手で消す） |
| MAM-PLAN-0219 | linux 拡張の資源（`NodeFile`・`NodeUser`・`NodeAptRepo`・`NodeArtifact`）を、mamelet が観測していない。ノードの revision に、その場所がないため（Waiting）。mamelet は 1 つのノードで種類ごとに上限（ファイル 256、ユーザー 64、ソース 32、artifact 64）までしか観測せず、Control Plane は、いま効いている宣言のものと許可のあるもの、plan した宣言のもの（名前の順）、ほかの宣言の plan が足したもの、の順に入れる。(1) 効いている宣言のもので埋まり、plan した宣言の新しいものが入らない: その plan を承認して apply すると、観測はその宣言のものになり、次の plan で計画される（ほかに変更のない plan は push では承認されないので、ホストで `mamela approve <digest>` と `mamela apply`）。(2) 一緒には入らないほかの宣言と交互に plan され、mamelet が報告する前に除かれた: 入れ替わりで場所を取る。どちらかを apply すると、それが場所を持つ。どちらも、宣言の数を減らしてもよい |
| MAM-PLAN-0225 | mamelet が保留中の更新を計算できない、またはその報告を Control Plane が読めない（Blocked）。`apt-get -s dist-upgrade` か、宣言の origin のパッケージの `apt-get -s install --only-upgrade` が失敗した（保留にしたパッケージ、入れられない依存）、宣言の origin から上げるパッケージが 1000 を超える（リリースの更新は手で）、mamelet が origin を断った。報告の変更行から計算した digest が報告値と異なる場合もここで止める。ノードの mamelet を確認し、新しい報告を受け取ってから再計画する |
| MAM-PLAN-0226 | ノードの dpkg が途中で止まっている（`/var/lib/dpkg/updates` に記録がある。更新か導入が途中で切れた。apt は `dpkg --configure -a` まで何も入れない。Blocked）。Mamela は直さない（途中のものを何でも動かすことになる）。ノードで `dpkg --configure -a`（求められれば `apt-get -f install`）を手で行い、plan し直す |
| MAM-PLAN-0230 | `NodeFile` を宣言どおりの内容で書いたが、元に戻した。同じ検査（`check`）の、同じノードで同じ apply が書いたファイルをすべて書いたあと、検査（`nginx -t`）が失敗したため、mamelet はそれらを書く前の内容・mode・所有者に戻し（なかったファイルは消し）、何も reload も再起動もしなかった。plan は、その内容の書き込みをもう一度承認するよう示し、検査が言ったこと（長さを限り、制御文字は書き出す）を出す。宣言を直す（検査が言う誤りを直す）。そのまま承認すると、同じ内容をもう一度書き、ノードの上の検査が読むもの（include するファイル、証明書）が変わっていなければ、また元に戻る。ファイルがその戻した状態の間、報告される |
| MAM-PLAN-0231 | `NodeFile` を書いたが、その検査がまだ走っていない（書いたあと、検査の前に mamelet が止まった）。Waiting。mamelet は、次に動き始めたとき（どの周でも、revision がなくても）、状態ディレクトリの記録（`linux-checks.json`。書く前に記録する）から検査をやり直し、失敗すればファイルを元に戻す。終わったことにはしない。次の報告を待つ |
| MAM-PLAN-0232 | `NodeFile` の検査が失敗したが、mamelet がファイルを元に戻せていない（Blocked。理由を示す。mamelet は周ごとにやり直し、何も reload も再起動もしない）。または、mamelet が検査の記録を読めない、読めずに状態ディレクトリに `linux-checks.json.corrupt` として除けた（検査の途中のものがあったかが分からない。`check` のあるファイルだけ）。原因を直す、またはノードで手で検査（`nginx -t`）し、通らないものを手で戻す。そのあと、除けたファイルを消して plan し直す |
| MAM-PLAN-0233 | mamelet は、既存の k3s のメンバーの CLI のリンクを作らない（Blocked）。宣言したリンクのパスに、通常のファイル・ディレクトリ・その他、または報告しない行き先のシンボリックリンクがある。または、パスにないが同じコマンドが PATH のほかの所（`/usr/bin/kubectl` など）にあり、作ると隠してしまう（install スクリプトも作らない）。そのメンバーのリンクは 1 つも変えない。人が確かめて動かすか、`K3s.existing_links` の `links` から外す |
| MAM-PLAN-0234 | `NodeAptPin` の観測待ち。mamelet の報告後に plan し直す。 |
| MAM-PLAN-0235 | `NodeAptPin` の観測不正・管理外ファイル・外部編集・危険な権限（Blocked）。専用の preferences を確認する。 |
| MAM-PLAN-0236 | `NodeUnattendedUpgradeExclusion` の観測待ち。mamelet の報告後に plan し直す。 |
| MAM-PLAN-0237 | `NodeUnattendedUpgradeExclusion` の観測不正・管理外ファイル・外部編集・危険な権限（Blocked）。専用の apt.conf 設定を確認する。 |
| MAM-PLAN-0203 | プロバイダーの変更が、別の宣言に対して計算されたもの（Blocked。観測し直す） |
| MAM-PLAN-0301 | 現在の宣言にないため保持する（理由を記録していない既定。0302〜0306・0308 が詳しい） |
| MAM-PLAN-0302 | 現在の宣言にないが、別の宣言（stack）が作った物なので保持する（ADR 0013）。作った宣言から消す |
| MAM-PLAN-0303 | 現在の宣言にないが、どの宣言が作ったかを記録する前に作った物なので保持する。`mamela claim <dir> --confirm` でその宣言の物にするか、プロバイダーの明示操作（`mamela act`）で消す |
| MAM-PLAN-0304 | 現在の宣言にないが、プロバイダーにその種類を削除する操作（`removes`）がないので保持する |
| MAM-PLAN-0305 | 現在の宣言にないが、policy の `removal = "retain"` なので保持する |
| MAM-PLAN-0306 | 現在の宣言にないが、プロバイダーが削除を用意できなかったので保持する |
| MAM-PLAN-0308 | 現在の宣言にないが、Mamela が引き継いだ物（`mamela act` の引き継ぎ）で、作った物ではないので保持する。Mamela は、引き継いだ物を削除しない（宣言の前からあった物である）。作成の記録の `plan_digest` が `act:` で始まるもの（以前の版の引き継ぎも同じ）。本当に消すなら、手で消すか、プロバイダーの削除の明示操作（`mamela act`）で消す |
| MAM-PLAN-0310 | 宣言から外れた `NodeFile`（いま効いている宣言、つまり最後に apply した plan の宣言が持ち、この宣言が持たない。ほかの宣言が plan しただけのものは示さない）。ファイルはノードにそのまま残る（Mamela はまだファイルを消さない）。plan を apply すると、mamelet はそれを観測しなくなる。消すなら手で |
| MAM-PLAN-0311 | 宣言から外れた `NodeUser`（MAM-PLAN-0310 と同じく、いま効いている宣言が持つもの）。ユーザーは、グループ・home・SSH の鍵とともにノードにそのまま残る（Mamela はユーザーを消さない）。plan を apply すると、mamelet はそれを観測しなくなる。消すなら手で（`userdel`） |
| MAM-PLAN-0312 | 宣言から外れた `NodeAptRepo`（MAM-PLAN-0310 と同じく、いま効いている宣言が持つもの）。ソースと鍵はノードにそのまま残り、apt はそれを読み続ける（Mamela はまだソースを消さない）。plan を apply すると、mamelet はそれを観測しなくなる。消すなら手で（2 つのファイルを消して apt-get update） |
| MAM-PLAN-0313 | 宣言から外れた `NodeArtifact`（MAM-PLAN-0310 と同じく、いま効いている宣言が持つもの）。ファイルはノードにそのまま残る（Mamela はまだ消さない）。plan を apply すると、mamelet はそれを観測しなくなる（記録は残る）。消すなら手で |
| MAM-PLAN-0314〜0319 | 予約（linux 拡張の、宣言から外れたものの保持） |
| MAM-PLAN-0307 | 現在の宣言にあるが、Mamela が別の宣言（stack）のために作った物なので、何も変えない（Blocked。その上のパッケージ・サービス・k3s は待つ）。同じ名前のリソースが 2 つの宣言にある。宣言を 1 か所にする（作った宣言から消すと、プロバイダーがその kind を削除できるなら、それは削除の plan になる）か、こちらの名前を変える |
| MAM-PLAN-0401 | 警告。動いている k3s の版から 7 マイナー版以上戻す宣言（`v1.37.2` から `v1.30.0` など）。Kubernetes は版を戻すことを支えず、新しい版が保存したものを古い版が読めないことがある。打ち間違いなら version と sha256 を直す。本当に戻すなら、その版のときに取ったスナップショットから復旧する（Mamela はクラスタを巻き戻さない）。plan の状態も操作も変えない |

## MAM-REC — 実行

| コード | 意味 | 対処 |
|---|---|---|
| MAM-REC-0001 | 保存された Plan が入力から再計算した結果と一致しない | 適用しない。新しく plan する |
| MAM-REC-0002 | 実行直前の観測で、リソースが Plan の前提と違っていた | 新しく plan してレビューする |
| MAM-REC-0003 | 操作の結果が不明 | もう一度 apply する（観測してから確認か再試行をする） |
| MAM-REC-0004 | 操作が失敗した | 原因を直して apply する（失敗した操作は再試行される） |
| MAM-REC-0005 | 別の worker がこの操作を実行中 | 終わるのを待つ |
| MAM-REC-0006 | 操作の一部が効いたあとで失敗した（部分的な成功） | 原因を直して apply する（観測してから、残りを続ける） |
| MAM-API-0201 | `mamela api` が、物の削除か k3s のマニフェストの書き込みを含む plan の承認を断った（GitHub の側からは承認できない）。HTTP 403 | Control Plane のホストで `mamela approve <digest>` を実行する |
| MAM-API-0202 | `mamela api` が `GET /v1/stacks` を持たない（`mamela` が `mamelacd` より古い）ので、`dirs` を省いた mamelacd が宣言の一覧を取れない | `mamela` を更新するか、`mamelacd.toml` に `dirs` を書く |
| MAM-REC-0007 | plan を作ったときとプロバイダーの契約が違う（マニフェスト、外部のプロバイダーのプログラム、API の接続先・資格情報・カタログ）。承認はその契約に対するもの。このとき apply は guard も呼ばない | 新しく plan して、レビューと承認をやり直す |
| MAM-REC-0008 | 削除の直前に世界を観測し直せなかったので、何も消さずに止まった。それより前の操作の結果は残る | プロバイダーが答えるようになってから、もう一度 apply する（観測してから、承認どおりのものだけを消す） |
| MAM-REC-0009 | この DB に対する別の apply が動いている（CLI の `mamela apply` と `mamela api` など）。apply は 1 つの DB につき 1 つずつ、前の apply のあとの世界を観測して行う。何も実行していない | 終わるのを待って、もう一度 apply する |
| MAM-REC-0010 | plan を作ったときの policy が、いま有効な policy と違う（policy のファイルを変えた、保護するノードを足した、observe-only の名前を足した・外した（policy の `observeOnly`、site の `observe_only`）、plan のときと違う `--policy` を付けた）。承認はそのときの policy の下での判断なので、何も実行していない | 新しく plan して、レビューと承認をやり直す。plan に `--policy` を付けたなら、apply にも同じファイルを付ける |
| MAM-REC-0011 | apply の最中に、承認が取り消された（`mamela revoke`）。まだ始めていない、承認が要る操作は実行していない。済んだ操作は戻らない | まだ要るなら承認し直す（`mamela approve`）。そうでなければ新しく plan する |
| MAM-REC-0101 | 適用後の再観測でも宣言全体は未収束 | 次の観測を待って再計画する。次の変更にはその計画のポリシー判定・承認が必要 |
| MAM-REC-0102 | 適用後の再観測に失敗した。実行した操作の結果は記録済みで、収束したかは分からない | 新しく plan して確かめる |

## MAM-APR — 承認

| コード | 意味 | 対処 |
|---|---|---|
| MAM-APR-0001 | `mamela revoke` で取り消す承認がない（承認していない、期限が切れた、すでに取り消した）。何も変えていない | 何もしなくてよい。承認が要るなら `mamela approve` |
| MAM-APR-0002 | その plan はすでに承認されている。承認の記録は書き換えない（承認者も期限もそのまま）ので、この要求は何も変えなかった。要求は event に残る。終了コードは 0 | 承認者や期限を変えたいなら、`mamela revoke` してから承認し直す |

## MAM-DB — 状態の DB（SQLite）

| コード | 意味 | 対処 |
|---|---|---|
| MAM-DB-0001 | DB のスキーマが、この Mamela が知っているより新しい（新しい版の Mamela が上げた）。開かずに止まる | DB を上げた版か、それより新しい Mamela を使う。この版に戻すなら、すべての Mamela のプログラムを止め、DB（と `-wal`・`-shm`）を別の場所に置き、上げる前に自動で作られた `<db>.pre-migrate-<この版のスキーマ>` を DB の場所に戻す。退避のあとに書いた状態は戻らない |
| MAM-DB-0002 | migration の前に DB の退避を作れなかったので、DB を変えずに止まった | DB のあるディレクトリを書き込めるようにする（退避は DB の隣に `<db>.pre-migrate-<旧版>` として作る。権限 0600）。空き容量も確かめる |

## MAM-PRV — 外部のプロバイダー

| コード | 意味 | 対処 |
|---|---|---|
| MAM-PRV-0001 | プロバイダーのプログラムとして実行できない。または、許していない import がある（実行していない） | ファイル・ソケット・HTTP を開くコードを除く（例: `net/http` や `os.ReadFile` を使うパッケージを import しない）。API への要求は `host/request` で送る |
| MAM-PRV-0002 | ネイティブのプロバイダーで、その実行ファイル・source・版を信頼する記録がない | WASM 版を使う。作者とその build を信頼できるときだけ `mamela provider trust` |
| MAM-PRV-0003 | プロバイダーがプロトコルを破った。またはマニフェストが不正。diff が、資源の spec では至りえない操作（マニフェストの `when`、ADR 0021）を返したときも、diff ごと断る | プロバイダーの不具合。stdout にはプロトコルのメッセージだけを書く（診断は stderr） |
| MAM-PRV-0004 | プロバイダーが、許されていない要求を求めた（送っていない）。observe 中の変更、diff 中の要求、許可にない呼び出し・パラメータ・対象・値・前提条件、期限切れ | プロバイダーの不具合か、宣言と許可の不一致。マニフェストに呼び出しとパラメータを宣言し、承認した対象と値だけを送る |
| MAM-PRV-0005 | 許可が変更と一致しない、期限が切れた、または使用済み。宣言にある資源の spec では至りえない操作（`when`、ADR 0021）を `mamela act` で頼んだときも（何もしない） | 新しく plan して承認する |
| MAM-PRV-0006 | プロバイダーのプログラムが止まった、または時間内に答えなかった | stderr の詳細を見る |
| MAM-PRV-0007 | プロバイダーが、頼まれたことをできなかったと答えた | メッセージに従う |
| MAM-PRV-0008 | プロバイダーの変更が、運用者の選んだカタログが許さない値を送る（カタログの `values`。たとえば IAM の path・信頼ポリシー・付けるポリシー）。plan の時点で止め、apply でも送る前に確かめる | プロバイダーの不具合か、宣言が許されない値を求めている。カタログを広げるのは、プロバイダーの作者がカタログを直し、運用者がそれを読んで（`mamela provider catalog`）選び直すときだけ |
| MAM-PRV-0009 | 宣言のツリーの Pome のプログラム（`program_sha256`）またはカタログ（`catalog_sha256`）が、運用者が `mamela.providers.toml` で固定したものと違う。何も起動せず、API に何も送らない。plan と apply の両方で確かめる（ADR 0015） | 宣言の Pome が変わった（版上げ、`[replace]`、`Pome.lock`）。意図した版上げなら、新しいプログラムとカタログを読み（`mamela provider catalog`、`mamela provider inspect`）、`mamela provider pin <宣言のディレクトリ> <provider>` が出す値を設定に書く。意図していなければ、宣言のツリーを誰が変えたかを調べる |
| MAM-PRV-0010 | プロバイダーが固定されていない（`program_sha256`、`pome:` のカタログの `catalog_sha256` がない）。警告（`mamela plan` が stderr に出す。従来どおり動く）。`strict_pins = true` のときは、設定の読み込みで拒否する | 宣言のツリーを書ける人が、運用者の資格情報で動くプログラムとカタログを選べる状態。`mamela provider pin` が出す値を設定に書き、すべて固定したら `strict_pins = true` にする |
| MAM-PRV-0013 | 運用者が `[trusted_pomes]` で信用した Pome が、固定した版でない。宣言が `[replace]` のディレクトリで差し替えた、または `Pome.lock` の hash が固定と違う（ADR 0018）。plan は provider を起動する前に止まる | 固定した版（`Pome.lock` の hash）を使う。版を上げたなら、運用者が Pome を読んでから `mamela provider pin <宣言のディレクトリ>` の出す行で `[trusted_pomes]` を書き直す。root の capability を受け取らなくなった Pome（K3s 0.3.0 から）の残った行なら、メッセージがそう言うので、行を消してよい（ADR 0022） |
| MAM-PRV-0014 | src に root の capability の名前（`AnyNode`、`AnyProvider`）を持つ Pome（何でも宣言できる Pome。Mamela の Pome 自身も）が、`[trusted_pomes]` にない。`strict_pins` なら拒否、なければ警告（ADR 0018）。`[replace]` のディレクトリは信用できない | 運用者が Pome を読み、`mamela provider pin <宣言のディレクトリ>` の出す行を `[trusted_pomes]` に写す。信用しない Pome には root を渡さず、`providers.Provider(name)`・`nodes.Extend(node, kinds)` で絞ってから渡す |
| MAM-PRV-0011 | カタログが、データを変えうる呼び出しを `read` としている（`PUT`・`PATCH`・`DELETE`、または `fixed` のない `POST`）。そのカタログは読み込まない。どのカタログのどの項目かをメッセージが言う | カタログの作者が、その呼び出しの効果を `change`・`restart`・`lose-data` に直す。RPC 型の API の読み取りなら、呼び出しを区別する `fixed`（`Action=...`、`X-Amz-Target`）を書く |
| MAM-PRV-0012 | provider の API への要求が失敗した（拒否された、名前が引けない、時間切れ、TLS の証明書、固定した指紋と違う、切られた）。メッセージは種類だけを言い、接続先（URL、host、port、path）は出さない（plan のエラーは PR コメントに載る）。接続先は Control Plane のログにある | API が動いているか、`api_url`・`tls_fingerprint` が合っているかを確かめる。メッセージの直し方に従う |

## MAM-SITE — site の規則

site（`mamela.site.toml`、`mamela-site/v1`）の規則に合わない変更。どのプロバイダーのマシンにも効く。

| コード | 意味 | 対処 |
|---|---|---|
| MAM-SITE-0304 | 作るマシンのネットワーク（seed の `network`）を site が許さない。範囲外の固定アドレス、許されていない DHCP。plan の時点で止め（何も保存しない）、apply でも seed を作る前にもう一度確かめる | site の `network.static_first`–`static_last` の中のアドレスを宣言する。`network.dhcp = true` なら `Dhcp` でもよい |
| MAM-SITE-0305 | プロバイダーの変更が、site の 1 台あたりの予算（vCPU、メモリ、ディスク）を超える。どのパラメータが大きさを決めるかは、運用者の選んだカタログ（`measures`）が決める。plan の時点で止め、apply でも送る前に確かめる | 宣言の大きさを予算の中にする。予算（`[budget]`）を広げるなら、理由を書いて人がレビューする |
| MAM-SITE-0306 | サイトに未登録のスタックか、必須の宣言が足りない | Pome 名と [サイトの条件](declaration-requirements.md)を確認して宣言を戻し、再計画する |
| MAM-SITE-0307 | サイト参照が未解決、または参照値、実行先や管理境界が計画時から変わった | [サイトの設定](declaration-requirements.md)、宣言の参照、指定したサイトファイルを確認し、再計画する |
| MAM-SITE-0308 | サイトの管理境界にスタックがない、または宣言が上限を超えた | `mamela caps --site FILE DIR` の差分を確認する。必要な拡大は管理者が独立にレビューする |
| MAM-SITE-0309 | 操作がサイトの管理境界外、または API の作用を分類できない | 対象、操作とカタログを確認する。作成・変更・削除の許可を管理者が見直したら再計画する |
| MAM-SITE-0310 | CP の定義が不正、または保護ホストを変更する | HTTPS の URL、待受 IP、ポートと保護対象を確認する |
| MAM-SITE-0311 | 実行先が重複、接続設定が不正、または CP がない | [実行方法の選択](standalone.md)を確認し、ノードごとに一つだけ指定する |

以前の LAB-0304・LAB-0305 と同じ番号にしてある。

## MAM-GIT — mamelacd（GitHub との同期、ADR 0012）

mamelacd（`internal/gitops`）が、GitHub や自分の判断について出すコード。commit status・ログ・PR やコミットのコメント・`mamelacd status` に出る。

| コード | 意味 | 対処 |
|---|---|---|
| MAM-GIT-0001 | GitHub がトークンを断った（401）。失効したか、このリポジトリへの権限がない | 新しいトークンを作り（Contents: read、Pull requests: read and write、Commit statuses: read and write）、`token_file` を書き換えて、`systemctl kill -s HUP mamelacd`（または再起動）。401 のときは、ファイルが変わっていれば自動で読み直す（docs/gitops.md） |
| MAM-GIT-0002 | GitHub が、このトークンにその操作を許さない（403 で、レート制限ではない）。コミットへのコメントには Contents: write が要り、ないときは 1 度だけログに出して、コメントを付けない | トークンの権限とリポジトリを確かめる。コミットへのコメントは任意で、権限を足さなくてもよい（理由は status とログにある） |
| MAM-GIT-0003 | GitHub のレート制限（403 または 429、Retry-After、X-RateLimit-Reset）。その時刻まで何も送らず、poll の間隔が延びる | 待つ。何も失われない。繰り返すなら、PR の数と `active_interval` を見直す |
| MAM-GIT-0004 | GitHub が 5xx を返した | GitHub 側の問題。次の poll でやり直す |
| MAM-GIT-0101 | 同じ変更が戻ってくる（apply が stale になり続ける、または apply したのに同じ plan がまた出る）回数が `retry_max + 1` に達したので、`sync = "push"` が自動では承認しない（head の状態 `stopped`） | 世界を変えているものか、変更が観測に出ない理由を調べる（`mamela plan`、Control Plane のホストの記録）。新しいコミットを push するか、ホストで `mamela approve <digest>`（次の poll で apply される） |
| MAM-GIT-0201 | 評価器が一時的に使えない（ツールチェーンの差し替え中 MAM-EVAL-0001、ビルドの時間切れ MAM-EVAL-0102、ディスクが満杯）ので、宣言のせいにせず、`retry` の間隔で評価し直す（head の状態 `eval-retry`） | 評価器の側（ホストのツールチェーン、ディスク）を直す。直れば自動で進む |
| MAM-GIT-0301 | 設定の login で動いたのが、固定した GitHub アカウント（数値 ID）と違う。改名で空いた login を別の人が取った、またはアカウントを作り直した。そのアカウントの PR・承認・push は信頼しない | 本人でなければ何もしなくてよい（信頼されていない）。本人のアカウントが変わったなら `mamelacd repin --config <toml> --login <login>` |
| MAM-GIT-0302 | 設定の authors・approvers の login が GitHub にない。何についても信頼されない | 設定の login を直す |
| MAM-GIT-0501 | `mamelacd status` が、最後の poll の終わりが `interval` の 3 倍より古い（レート制限の待ちを除く）ことを見つけた、または heartbeat がない。止まっている疑い | `systemctl status mamelacd`、`journalctl -u mamelacd -n 100`。API（`mamela api`）が答えているか確かめる |
| MAM-GIT-0601 | 健康の変わり目を webhook に送れなかった（ADR 0020）。1 分おきに 5 回まで送り直し、あきらめたら 1 度だけ出す。poll は止めない | `notify_webhook_file` の URL（https か、ループバックへの http）と、webhook の側を確かめる。状態は commit status `mamela/health: <dir>` と `mamelacd status` にある。次の変わり目で数え直す |
| MAM-GIT-0701 | 先頭の宣言の capability（ADR 0021）が、最後に apply した先頭のものと違う。ログに 1 度、commit status `mamela/capabilities: <dir>`（いつも success）に出し、増えたときは webhook にも送る。何も止めない | 差分（status、ログ、PR の plan のコメント、`mamela check --diff <sha> <dir>`）を読む。意図していなければ宣言を戻す |
| MAM-GIT-0702 | `capability_expansion = "host"`: capability が増えた（または分からない: 古い API、まだ基準がない）plan を、push では承認しない | Control Plane のホストで差分を読み、`mamela approve <digest>`（次の poll で apply する）。以後はそれが基準になる |
| MAM-GIT-0703 | Control Plane の局所 API が capability を返さない（mamela が ADR 0021 より古い）。`capability_expansion = "host"` のときだけ 1 度出し、push は何も承認しない | Control Plane の mamela を mamelacd と同じ版にする |
| MAM-GIT-0704 | capability が増えたことを webhook に送れなかった。1 分おきに 5 回まで送り直し、あきらめたら 1 度だけ出す。poll は止めない | `notify_webhook_file` の URL と webhook の側を確かめる。差分は commit status とログにある |
| MAM-GIT-0705 | `mamelacd caps` が現在の保存済み plan と基準を比較できない | `dirs`、`state_db` と実行ユーザーを確認する。初回や古い API では両方の版を確かめ、正常な poll 後に再確認する |

## MAM-HEALTH — 健康（ADR 0020）

資源の健康（`ok`・`degraded`・`unhealthy`・`unknown`）の理由。`mamela health`、`mamela plan` の後の要約、commit status `mamela/health: <dir>`、mamelacd のログと通知に出る。健康は何も決めない（承認・停止・apply をしない）。プロバイダーの理由（`PVE-*` など）は、プロバイダーが決める。

| コード | 状態 | 意味 | 対処 |
|---|---|---|---|
| MAM-HEALTH-0001 | unknown | プロバイダーが健康を返さない（`Observed.health` を知らない、古いプロバイダー） | 何もしなくてよい。マシンなら、mamelet の規則（0101 など）が状態を言う。プロバイダーの作者は [provider-authoring.md](provider-authoring.md) の「健康」 |
| MAM-HEALTH-0002 | unknown | 観測されていない（まだない）、または観測が古くて言えない | 作る plan を apply する。古いなら、mamelet の規則（0102）を見る |
| MAM-HEALTH-0003 | unknown | プロバイダーの健康の形が違う（知らない状態、コードのない理由、理由が 8 つより多い）。その部分は表示しない | プロバイダーの作者に知らせる |
| MAM-HEALTH-0101 | unhealthy | 起動から 15 分を過ぎても、mamelet が一度も報告していない（MAM-PLAN-0110 と同じ判断） | 起動で止まっていないか（コンソール）、Control Plane に届くか。引き継いだマシンなら `mamela controlplane enroll` |
| MAM-HEALTH-0102 | unhealthy | mamelet の最後の報告が、policy の `maxObservationAgeSeconds`（既定 10 分）より古い | マシンが落ちた、mamelet が止まった、Control Plane に届かない。`journalctl -u mamelet`、マシンの状態 |
| MAM-HEALTH-0103 | unknown | マシンが止まっている。その上のものは観測されない | 止めたのが意図どおりなら何もしない。動かすのは宣言とプロバイダー |
| MAM-HEALTH-0104 | degraded | mamelet が Control Plane の revision を拒んでいる。承認した変更がノードに届かない | `mamela plan` の MAM-PLAN-0130 の理由と hint |
| MAM-HEALTH-0105 | unknown | マシンが起動したばかりで、mamelet がまだ報告していない | 待つ |
| MAM-HEALTH-0201 | unhealthy | `running` と宣言したサービスが動いていない | `journalctl -u <service>`。ずれとして plan にも出る（`self_heal` で戻す、またはホストで承認） |
| MAM-HEALTH-0202 | unknown | `running` と宣言したサービスが、まだ入っていない | それを入れる plan（パッケージなど）を apply する |
| MAM-HEALTH-0301 | degraded | プロバイダーの guard が warn を出した（理由にプロバイダーのコード） | `mamela guard <pome-dir>`、プロバイダーの文書 |
| MAM-HEALTH-0302 | unhealthy | プロバイダーの guard が block を出した。この状態では apply は何も送らない | `mamela guard <pome-dir>`、プロバイダーの文書 |
| MAM-HEALTH-0303 | unknown | プロバイダーの guard を実行できなかった（API に届かない、設定がない） | `mamela guard <pome-dir>`、`mamela.providers.toml` の guard の設定 |
| MAM-HEALTH-0401 | — | mamelacd が健康を聞けなかった（API が答えない、評価・観測に失敗した）。同じ理由は 1 度だけログに出し、`health_interval` ごとに聞き直す。状態と commit status は前のまま | `mamela api` の状態、Control Plane のホストで `mamela health <pome-dir>` |
| MAM-HEALTH-0402 | — | Control Plane の API に health がない（`mamela` が mamelacd より古い）。1 度だけ出し、健康を見ずに動き続ける | `mamela` を更新し、mamelacd を再起動する |
| MAM-HEALTH-1001 | unhealthy | 既存の k3s（`NodeK3sExisting`）: k3s が動いていない | `systemctl status k3s`（agent は `k3s-agent`）、`journalctl -u k3s` |
| MAM-HEALTH-1002 | unhealthy / degraded | 既存の k3s: Kubernetes の node が Ready でない（unhealthy）、どの server も node を挙げない（degraded） | `kubectl get nodes`、kubelet のログ。ノード名がマシン名と同じか |
| MAM-HEALTH-1003 | unhealthy | 既存の k3s: server が自分の etcd を読めない | その server の k3s と etcd。版上げは止まる（ADR 0019） |
| MAM-HEALTH-1004 | degraded / unhealthy | 既存の k3s: etcd のメンバーに healthy でないものがある。過半数が healthy なら degraded、そうでなければ quorum を失っていて unhealthy | healthy でないメンバーの server を見る。quorum を失ったら k3s の復旧手順 |
| MAM-HEALTH-1005 | degraded | 既存の k3s: etcd のメンバーが、宣言の server と違う（足りない、余分、learner） | すべての server を宣言する、またはメンバーを直す（MAM-PLAN-0206 と同じ） |
| MAM-HEALTH-1006 | degraded | 既存の k3s: 版上げが失敗した記録がある。クラスタの版上げは止まる | `mamela plan` の MAM-PLAN-0207 の hint（原因を見て、記録を消す） |
| MAM-HEALTH-1007 | unknown | 既存の k3s: mamelet が k3s を観測できない、報告を読めない | 理由の文。mamelet と Control Plane の版をそろえる |
| MAM-HEALTH-1008 | degraded | 既存の k3s の CLI のリンク（`NodeK3sExistingLinks`）: 宣言したリンクが `k3s` を指していない（ない、別の写しを指す、通常のファイル）。そのリンクで動くのは、ノードの k3s と違うもの | `mamela plan` の `<node>/k3s-links`（MAM-PLAN-0233 なら人が動かす） |

## MAM-ACT — 明示操作（`mamela act`）

プロバイダーの明示操作（削除、再起動、引き継ぎ。ADR 0006）。plan には入らず、人が名前を打ち直したときだけ行う。

| コード | 意味 | 対処 |
|---|---|---|
| MAM-ACT-0100 | その名前のプロバイダーのリソースがない（宣言にも、Mamela が作って残っているものにもない）。または、その名前が複数のリソースを指す | 名前を確かめる。複数あれば ID（`"ProxmoxVM web"` のような `<kind> <name>`）で指す |
| MAM-ACT-0101 | その操作は、そのプロバイダーのその kind の明示操作ではない | メッセージに出る、その kind の明示操作から選ぶ |
| MAM-ACT-0102 | 対象が存在しない | 何もしなくてよい |
| MAM-ACT-0103 | 引き継ぎの対象が、もう Mamela のもの | 何もしなくてよい |
| MAM-ACT-0104 | プロバイダーが、対象を引き継げる（`adoptable`）と報告していない。Mamela は、プロバイダーが Mamela の作ったものと認めたものか、人が取り込んだもの（`mamela import terraform`）しか引き継がない | 対象が本当に Mamela の作ったものか確かめる。Terraform の管理下にあるなら `mamela import terraform` で取り込む。そうでなければ Foreign のまま |
| MAM-ACT-0105 | Mamela に、対象を作った記録がない（Foreign、または作成が終わっていない）。Mamela は自分のものにしか明示操作をしない | 作成が途中なら、plan・apply で仕上げる |
| MAM-ACT-0106 | `--confirm` の値が対象の名前と違う。何も変えていない | 名前を正しく打ち直す |
| MAM-ACT-0201 | 操作の結果や完了後の状態を確かめられなかった | 表示された操作 ID を `mamela act --recover <operation-id>` に渡して再観測する。変更要求は再送しない |
| MAM-ACT-0202 | 操作が失敗した（または一部だけ効いた） | メッセージの原因を直してから、もう一度実行する |
| MAM-ACT-0204 | 復旧対象の操作・資源・プロバイダー契約が一致しない、または旧形式の記録に復旧用の identity がない | 元の契約を使う。旧形式は実物と監査記録を確認する |
| MAM-ACT-0205 | 明示操作の途中で所有記録やノードの登録が変わったため、新しい登録を保持した | 同名資源の再作成・再登録を確認する。古い操作で新しい登録を消さない |

## MAM-PKI — 証明書と鍵（mamelet の登録、Control Plane の identity）

CP と mamelet の mTLS の証明書、CP の CA と署名鍵。手順は [recovery.md](recovery.md)。

| コード | 意味 | 対処 |
|---|---|---|
| MAM-PKI-0101 | mamelet の証明書が 30 日以内に切れる（更新されていない）。CP のログ（そのノードが来たとき、6 時間に 1 回、起動時と毎日）、`mamela plan` の警告、`mamela controlplane agents` | 0.3.2 以降の mamelet は、0.3.2 以降の CP から自分で更新する。mamelet を更新するか（[mamelet-update.md](mamelet-update.md)）、切れる前後に `mamela controlplane reenroll --node <名前>` |
| MAM-PKI-0102 | mamelet の証明書が切れた。CP は握手で断る（CP のログ。TLS の失敗に足す）。ノードの mamelet のログにも出る | 再登録する（`reenroll`、recovery.md の 6.3） |
| MAM-PKI-0103 | CP のサーバー証明書が 30 日以内に切れるので、動いたまま出し直した（情報）。出し直せないときは、そのエラーと、鍵のディレクトリへの書き込み権限の確認 | 何もしない。出し直せないときは `controlplane.state_dir` の権限 |
| MAM-PKI-0104 | mamelet が証明書を更新できない（ノードのログ）。CP が古くて要求を知らない（404）か、CP が断った | CP を更新する（先に CP、次に mamelet）。CP のログに理由がある。1 時間ごとに再試行する |
| MAM-PKI-0105 | 更新の要求を CP が断った。証明書の残りがまだ寿命の半分より多い（409） | 何もしない（mamelet は残り 1/3 になってから頼む） |
| MAM-PKI-0106 | CP の CA が 1 年以内に切れる（毎日のログ）。mamelet は CA を 1 つだけ固定していて、重ねて信頼できない | recovery.md の 6.4（全ノードの再登録）を、時間を決めて行う |
| MAM-PKI-0201 | **起動を拒否した。** DB に登録済みの mamelet があるのに、CA か revision の署名鍵のファイルがない（`serve`・`apply`・`api`・`backup`）。新しく作ると、固定している全 mamelet が止まる | 鍵を戻す（`mamela restore`、またはバックアップの `cp/`）。本当に失ったなら `mamela controlplane new-keys --confirm`（DB は残る。全ノードの再登録） |
| MAM-PKI-0203 | 鍵はあるが DB が新しい（なかったので、起動時に作った）。登録済みの mamelet がなく、全 mamelet が断られる（`serve` の起動時のログ） | DB を戻す（`mamela restore`）。なければ、ノードごとに `reenroll --node <名前> --vmid <vmid>` |
| MAM-PKI-0301 | `reenroll` の対象のノードが DB にない、または VMID が登録と違う | `mamela controlplane agents` で名前を確かめる。DB を失ったノードは `--vmid` を付ける |
| MAM-PKI-0302 | `new-keys` を断った。鍵のディレクトリに、CA か署名鍵のファイルが一部ある | 残すなら戻す。替えるなら、古い CA・署名鍵のファイルを自分で移してから |
| MAM-PKI-0303 | `controlplane enroll` を断った。そのノードは Control Plane が管理するマシンではない（plan が Mamela の物として観測しておらず、revision がない）。トークンは出していない | 先に引き継ぐ。宣言に ID を書き、plan（MAM-PLAN-0114）、プロバイダーの引き継ぎの明示操作（`mamela act --confirm`）、もう一度 plan |
| MAM-PKI-0304 | `controlplane enroll` を断った。`--vmid` が、plan が観測したそのノードの ID と違う。別のマシンへのトークンは出さない | マシンの ID を確かめる。ノードが別のマシンになったなら、先に plan する |
| MAM-PKI-0305 | `controlplane enroll` を断った。そのノードには登録済みの mamelet がある | 証明書が切れただけなら `controlplane reenroll`。入れ直して登録を置き換えるなら `--reenroll` を付け、スクリプトも `--reenroll` で実行する |

## MAM-BAK — バックアップと復元

`mamela backup`、`mamela restore`、古い DB の検出。手順は [recovery.md](recovery.md)。

| コード | 意味 | 対処 |
|---|---|---|
| MAM-BAK-0001 | `backup` の出力先がすでにある（上書きしない） | 新しい名前にする |
| MAM-BAK-0002 | バックアップできない（DB がない、鍵がまだない）、または、バックアップの archive が復元できない（欠け、書き換え、知らないファイル、manifest と違う sha256） | archive は `mamela backup` が書いたままのものを使う。転送で壊れたなら、取り直す・前のものを使う |
| MAM-BAK-0003 | `restore` の先に、DB か鍵がすでにある。何も変えていない | 何もないホストで戻す。または自分で移す。`--replace` なら `名前.before-restore-<時刻>` に移して残す |
| MAM-BAK-0004 | バックアップの DB を、この Mamela は開けない（新しい版の schema など） | バックアップを作った版以上の Mamela で戻す |
| MAM-BAK-0101 | **DB が mamelet より古い。** ノードが受け入れた revision の serial が、この DB のものより大きい（古いバックアップから戻した）。mamelet は小さい serial の revision を断る（CP のログ。6 時間に 1 回） | より新しいバックアップを戻す。なければ、そのノードの `state.json` の `lastSerial` を 0 にする（recovery.md の 5） |

## MAM-NODE — ノードの identity と配信

| コード | 意味 | 対処 |
|---|---|---|
| MAM-NODE-0101 | 同名ノードのマシン ID が変わった | 旧登録の失効を確認し、現ノードで再計画する |
| MAM-NODE-0102 | `controlplane.move_to` があるが、plan は接続先を変えない | 新しい CP の準備後、`mamela controlplane redirect` を実行する |
| MAM-NODE-0103 | 宣言が固定した mamelet の sha256 を、この Control Plane は配っていない（`controlplane.mamelet_binary` の sha256 が違う）。plan の警告で、digest には入らない | その binary を `controlplane.mamelet_binary` に置いて `mamela serve` を再起動するか、配っている版を宣言に書く |
| MAM-NODE-0201 | CP が、ノードの `wait` の要求を断った。同じノードの待ちが 2 つあるところに、新しい要求が来て、古いほうを閉じた（409）。mamelet は通常の間隔に戻るだけ | 何もしない。繰り返すなら、同じ名前の mamelet が 2 つ動いていないか |
| MAM-NODE-0202 | CP が、登録・更新・報告の要求を断った。本文が大きすぎる（413。登録と更新は 16 KiB、報告は 1 MiB）、または 10 秒以内に届かなかった（408） | mamelet 以外が送っていないか。ネットワークの遅延 |

| MAM-NODE-0104 | 拡張の操作の許可を、その拡張を受け取らない mamelet のノードに出さなかった（plan のあとに mamelet が古いものに戻ったなど）。plan は MAM-PLAN-0122 で止める | mamelet を更新して、もう一度 plan する |
| MAM-NODE-0105 | 配送後の結果が不明 | ほかの経路で再送せず、接続を確認し、観測後に計画を見直す |
| MAM-NODE-0106 | 登録、実行方法、署名済み revision、対象操作などの照合に失敗 | 登録とサイト、実行中の操作を確認し、観測後に再計画する |
| MAM-NODE-0107 | pull 用のバイナリがない | controlplane.mamelet_binary を指定するか、対象を SSH または Local に設定する |
| MAM-NODE-0120 | 承認が切れたので、ノードに許可を出さなかった。apply が長く（イメージの取り込みなどで）、承認の期限を過ぎてからノードの操作に着いた | 承認し直して、もう一度 apply する |

`mamela act` は、ほかに MAM-POL-0308（Control Plane のホスト）、MAM-POL-0312（観測だけの名前。引き継ぎの操作のほか。`--policy` のファイルと site の `observe_only` を読む）と、guard の block（何も送らない）で止まる。
