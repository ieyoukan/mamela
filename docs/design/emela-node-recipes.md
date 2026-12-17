# ノードの設定を Emela で組み立てる

Emela に移す判断基準は、**宣言の入力だけで望む状態が決まるか**。たとえば、セキュリティ更新を受けたい配布元は宣言で決まる。更新するパッケージと版は、ノードが実際に持っているパッケージと APT の一覧を観測して初めて決まる。後者は承認対象なので、観測、計画、実行直前の再確認を Go で行う。

## mamela-apt でできること

[`pome/apt`](../../pome/apt/src/lib.emel) は `Apt` として import する。既存の [Mamela の Pome](../../pome/mamela/src/lib.emel) と同じ Graph を出す。利用側は従来の宣言をそのまま使ってもよい。

| Emela の呼び出し | 使う effect | Graph に残るもの |
|---|---|---|
| `Apt.packages(m, names)` | `Mamela.Packages` | 呼び出し内で重複を除き、名前順に 1 件ずつ `NodePackage` |
| `m.apt_repo(Apt.source(...))` | `Mamela.AptRepos` | ミラーと suite の優先順を保つ `NodeAptRepo` |
| `Apt.upgrades(m, origins)` | `Mamela.AptUpgrades` | origin の接頭辞を重複なく並べた `NodeAptUpgrades`。ノードごとに 1 件 |

`Apt.package_names`、`Apt.source`、`Apt.origin_prefixes` はノードを受け取らず、値を返す（`uses {}`）。その値を既存の effect に渡すのがレシピの役割である。[Pome のテスト](../../pome/apt/test/apt_test.emel)で、3 種類のリソースを直接宣言したときと同じ Graph が得られることを確かめている。

通常のアーカイブには `Apt.Archive`、パスを直接指定する配布元には `Apt.Flat` を使う。署名鍵には `Apt.Pinned` で SHA-256 を渡すか、`Apt.FromSum` で宣言の `mamela.sum` にある値を使う。空のハッシュを `Pinned` に渡すと評価が止まる。鍵のダウンロード、ハッシュの照合、ファイルの配置は mamelet が担う。

`Apt.DebianSecurity` などが選ぶのは更新の候補。配布元の宣言でパッケージの取得先が限定されたり、許可する origin が増えたりすることはない。Control Plane の policy と mamelet のローカル設定がそれぞれ許可を判定する。

[評価用の例](../../examples/apt/src/main.emel) は架空のマシンと配布元を使う。チェックアウトのルートで次を実行すると、マシン 1 台、配布元 1 件、パッケージ 2 件、更新条件 1 件と、それらが必要とする操作を確認できる。実機への適用には使わない。

```sh
go run ./cmd/mamela eval --twice examples/apt
go run ./cmd/mamela caps examples/apt
```

## plan と mamelet が使う書式

`NodeAptRepo` では、鍵を取得して判明する形式により `Signed-By` の末尾が `.asc` か `.gpg` になる。宣言時に鍵を取得せず、plan と実機で同じバイト列を作るため、書式と値を次のように分けた。

1. [deb822.emel](../../pome/apt/src/deb822.emel) に項目の順番、任意の行、改行を書く。同じ関数で具体的な値を使った表示例とひな形を生成する。
2. 開発時に[生成用のテスト Pome](../../internal/evaluate/testdata/apt-sources/src/main.emel) を、固定したツールチェーンと通常の WASM サンドボックスで実行する。出力は [apt.sources.tmpl](../../internal/ext/linux/apt.sources.tmpl) として差分をレビューし、Go バイナリに組み込む。
3. [AptSources](../../internal/ext/linux/aptrepo_sources.go) が検証済みの値を埋める。宣言も revision もテンプレートを渡せない。plan の比較と表示、mamelet の書き込みが同じ関数を使う。ノードに Emela は不要。

宣言が使う Pome と、バイナリに組み込むひな形は、更新の単位が異なる。宣言で `[replace]` を使って `Apt` を差し替えても、変えられるのは Graph の値までである。たとえば URI に改行を入れて `Trusted: yes` を足そうとすると、[Graph の検査](../../internal/evaluate/apt_test.go)で拒否される。ひな形自体を変える場合は Mamela のリリースが必要で、[既存の出力例と許可する項目](../../internal/ext/linux/aptrepo_test.go)も検査する。

書式を変更したときだけ次のコマンドで再生成する。`scripts/check.sh` は生成結果の一致を検査し、ファイルは更新しない。書式の変更で既存ファイルが書き換わる場合は、plan の差分もレビューする。

```sh
go test ./internal/evaluate -run '^TestAptSourcesTemplate$' -update-apt-sources
git diff -- internal/ext/linux/apt.sources.tmpl
scripts/check.sh
```

## Go 側の責務と配置

| 段階 | 場所 | 守ること |
|---|---|---|
| 宣言の評価 | `internal/evaluate`、`internal/graph`、`internal/ext/linux` | 依存と WASM の import を検査し、標準出力の Graph を厳格に読む。レシピを経由しない入力にも同じ検証を行う |
| APT の変更集合 | [internal/apt](../../internal/apt) | 文字列を解析して版、origin、変更行、digest を得る。OS や policy には依存しない。読めない変更行があれば集合全体を破棄する |
| 報告と revision | `internal/noderev/apt.go`、`internal/ext/linux/upgrades_wire.go` | 導入の報告は版が 1 つ、更新は変更前後の版を持つ。既存の形式に合わせてから digest を計算する |
| 計画・状態判定 | [internal/plan](../../internal/plan) | 種類別の `Planner` を登録する。policy の判定、ノードの保護、plan の digest は共通処理。health は承認に使わない |
| 操作の許可 | [internal/provider/node](../../internal/provider/node) | 種類別の `GrantFunc` が revision の変更を組み立てる。対象ノードの登録、試行番号、操作 ID、期限を共通処理で確認する |
| 観測・実行 | [internal/mamelet](../../internal/mamelet)、[linux 拡張](../../internal/ext/linux) | 署名とノードの照合、許可済みの固定コマンド、ローカル制約、結果記録と再観測を担う |

導入、systemd、mamelet 更新は plan と node provider の両方で `apt.go`、`systemd.go`、`mamelet.go` に分けた。mamelet では同じ順に `apt.go`、`systemd.go`、`update.go` を見る。配布元と更新は引き続き linux 拡張の `aptrepo*` と `upgrades*` にあり、[拡張のバージョン交渉](node-extensions.md)も維持する。

更新の報告で変更行と digest が一致しなければ `MAM-PLAN-0225` で停止する。許可を作る時点でも照合し、mamelet が実行直前に再計算する。途中で候補が変わったら、新しい観測から再計画する。宣言だけで操作や削除を許可する経路は増やさない。

## systemd の unit を作る

[Systemd.unit](../../pome/systemd/src/lib.emel) はアプリ名、実行ユーザー、再起動条件から unit を組み立てる。`Systemd.service` が `Mamela.Files` と `Mamela.Services` を使って既存の `Mamela.systemd_service` に渡す。実行ファイルは `/opt/<アプリ名>/bin/<アプリ名>` に固定し、ユーザーと実行ファイルの配置は別に宣言する。引数、追加の指令やパスが名前に混ざると評価を拒否する。

[テスト](../../pome/systemd/test)では手書きの unit と生成した unit の文字列と Graph を比較する。利用者は任意のファイルも宣言できるため、この生成器の制約だけを根拠に権限を与えない。unit 本文は引き続き plan でレビューする。

## 次に移す候補

| 機能 | Emela に寄せる候補 | Go に残す判断と処理 |
|---|---|---|
| systemd | サービス群、unit、設定ファイルと再起動対象の組み合わせ | 実際の起動状態、起動を待つ条件、修復の許可と期限、systemctl |
| Linux のユーザー・ファイル・配布物 | アプリごとのユーザー、所有者、配置先、配布物の URL とハッシュの組み合わせ | 保護パス、リンク追跡の拒否、ダウンロードの照合、検査失敗時の巻き戻し |
| k3s | `pome/k3s` の役割ごとの構成と manifest。固定 unit の書式は `K3sUnit` の出力一致を確認してから検討 | 実行引数の制限、参加用の秘密、Ready の確認、複数ノードの更新順 |
| mamelet 更新 | 対象ノードごとの希望バージョンとハッシュの選択 | 配布、自己検証、再起動、報告途絶時の復旧 |
| 外部 provider | provider の Pome に置く入力の型、既定値、複数リソースの組み立て | ホストでのカタログ照合、所有権、guard、操作の許可と通信 |

移行時は、まず既存の effect だけを受け取る関数を書き、直接宣言したときと同じ Graph、plan、必要権限になることを確かめる。新しい観測や特権操作が必要なら、[ノード拡張](node-extensions.md)として検証、失敗時の記録、中断後の再試行から設計する。現在の宣言用 WASM は標準入力や任意のホスト関数を使えない。provider の通信、SQLite への操作意図の記録、承認の検証はこの移行の対象外とする。
