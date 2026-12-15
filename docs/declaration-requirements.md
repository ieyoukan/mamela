# 宣言に必須の項目を決める

`mamela.caps` は許可する操作の上限を示す。容量や起動方針を宣言から外すと、必要な権限が減るだけで、従来の lock では計画を止められない。引き継いだマシンを宣言し続けるには、スタックのルートに `mamela.require.toml` を置く。以下は架空のプロバイダーの例。

```toml
schema = "mamela-require/v1"

[[require]]
provider = "example"
kind = "ExampleMachine"
names = ["app", "db"]
fields = ["cpu", "memoryMib", "onboot"]
node_kinds = ["NodeService"]
```

* `names` の全資源が必要になる。新しい名前の追加は可能。
* その kind の全資源で、追加分も含めて provider と spec の最上位の各フィールドを検査する。キーは生成された JSON の表記で指定する。省略、空文字、null は拒否する。false と 0 は指定済み。値の妥当性はプロバイダーが検査する。
* 任意の `node_kinds` は各マシンで宣言するノード資源の種類。種類ごとに少なくとも一つ必要になる。個別のサービス名や設定値までは固定しない。
* 1 kind につき 1 ルール。TOML のキーは英小文字とアンダースコアで書く。サイト側の `[[declaration]]` 以下にも同じ規則を適用する。値に書く kind やフィールド名の大文字小文字はそのまま使う。ファイルは 64 KiB 以下の UTF-8 の通常ファイル。リンク、未知のキー、空のルールは拒否する。
* 評価後のグラフを検査する。条件を満たすグラフは変えず、権限・所有権・操作も増やさない。条件を満たさない場合は `eval`、`check`、`caps`、`pin`、`plan` が失敗する。観測や取得の前に止まる。

## Control Plane の独立した検査

Git に書ける人はファイルごと消せる。ホストでも必須にする場合は、運用者が確認した最小条件を `mamela.site.toml` に置く。**1 件でも設定すると、一覧にないスタックはすべて拒否する。** この Control Plane で使う全スタックを一緒に登録する。空の一覧は設定エラー。

```toml
[[declaration]]
stack = "example.invalid/production"
[[declaration.require]]
provider = "example"
kind = "ExampleMachine"
names = ["app", "db"]
fields = ["cpu", "memoryMib", "onboot"]
node_kinds = ["NodeService"]
```

`stack` は Pome.toml の name。サイトのルールは Git 側のファイルと独立して、CLI と API の plan と apply で検査する。保存済みの plan も apply 時点のサイトと保存済みのグラフで検査する。ルールを設定しないサイトと、ファイルのない宣言には従来の挙動が残る。スタック名は申告値であり、認証には使えない。リポジトリへの書き込み権限、プロバイダーの guard と policy は引き続き必要。

最初は既存の観測値に合わせる。実機の構成を変えるコミットと分け、`mamela check`、`mamela caps --check` と plan で確認する。権限が増えるときは、`mamela caps --write` の差分と実際の権限を確認する。意図的に管理範囲を狭める場合はサイトの条件も明示的に見直す。必須項目の解除は削除の承認にはならない。

## サイトで決める値

外部プロバイダーの必須文字列に、運用者が決めた固定値を渡せる。例えば上の `[[declaration]]` で `fields` に `"profile"` を加え、宣言の `app` の `profile` に `"site:app.profile"` と書く。該当スタックの設定に以下を加える。

```toml
[[declaration.bind]]
kind = "ExampleMachine"
name = "app"
field = "profile"
value = "west"
```

指定したリソースとフィールドだけで、文字列全体が `site:<name>.<field>` に一致したときに解決する。必須一覧にない名前やフィールド、同一項目の二重登録、空文字、制御文字を拒否する。外部ファイル、環境変数、Emela の実行中には値を渡さない。サイト設定がない場合は文字列のままプロバイダーに渡る。プロバイダーは未解決の参照を拒否する必要がある。

`eval` とオフラインの `caps` は参照をそのまま扱う。サイトを使う plan は解決済みの値で権限を再検査し、revision を決める。API の revision 照合、health、act も同じ解決を行う。apply は保存した値と現行の設定を照合し、値が変わっていたら再計画を求める。設定を外す場合は承認済みの旧 plan を先に失効させる。

**秘密には使えない。** 値は SQLite の revision に残り、plan やログ、GitHub のコメントなどに現れる場合がある。認証情報はプロバイダーの専用設定で管理する。
