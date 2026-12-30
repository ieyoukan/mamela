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

`stack` は Pome.toml の name。任意の `dir` は宣言のリポジトリでのディレクトリで、mamelacd の `dirs` を省いたときに使う（[gitops.md](gitops.md)）。サイトのルールは Git 側のファイルと独立して、CLI と API の plan と apply で検査する。保存済みの plan も apply 時点のサイトと保存済みのグラフで検査する。ルールを設定しないサイトと、ファイルのない宣言には従来の挙動が残る。スタック名は申告値であり、認証には使えない。リポジトリへの書き込み権限、プロバイダーの guard と policy は引き続き必要。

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

プロバイダーの spec の最上位で、文字列全体がそのリソースとフィールド自身を指す `site:<name>.<field>` と一致するときだけ参照として扱う。対応する設定がない場合は、サイトファイル自体がなくても観測前に `MAM-SITE-0307` で止まる。別の名前やフィールドを指す文字列、文中の部分一致、入れ子の文字列は置換しない。設定した項目に宣言で直接値を書くこともできない。

サイト側では必須一覧にない名前やフィールド、同一項目の二重登録、空文字、制御文字、`site:` で始まる値を拒否する。値は 4096 バイトまでの 1 行で、ファイルや環境変数を参照できない。Emela の実行中には渡さない。

`eval` とオフラインの `caps` は参照をそのまま扱う。plan は解決済みの値で権限を再検査し、revision を決める。API の revision 照合、health、act、claim も同じ解決を行う。

plan は対象スタックの全 binding を指定先の順に並べ、その digest を観測スナップショットに記録する。apply はプロバイダーの起動前に digest と解決済みの値を現在のサイトと照合する。追加・削除・値の変更があれば旧 plan は適用できない。宣言と設定をそろえて再計画する。記載順の変更や他のスタックの binding は影響しない。`mamela plan --replay` は保存済みの入力だけで検証できる。

**秘密には使えない。** 値は SQLite の revision に残り、plan やログ、GitHub のコメントなどに現れる場合がある。認証情報はプロバイダーの専用設定で管理する。

<a id="boundary"></a>
## サイトの管理境界

`[[declaration.require]]` で必須の宣言を、`[[boundary]]` で許容する操作の上限を設定できる。両者は独立に有効になる。境界の導入は任意。最初の境界を追加した時点で、この Control Plane に未登録のスタックは対象外になる。

1. 運用者が信頼するバイナリで、**全スタック**の候補を出す。サイト参照のある宣言では次のようにサイトも指定する。出力には解決済みの値が出るので公開しない。

   ```sh
   mamela caps --site mamela.site.toml --boundary ./app
   ```

2. 管理者が候補のリソース、操作、権限と対象、ノードへの許可を読み、不要な作成や変更を無効にする。候補の `allow_delete` は false。明示操作の名前が含まれていても、この設定では削除やデータ喪失の恐れのある操作はできない。既存の制限もすべて残る。
3. レビューした `[[boundary]]` を管理者だけが変更できるサイトに追加する。CLI は自動で書き込まない。スタックを管理するホストの全経路で同じサイトを使う。宣言を書く人にホストの実行権やサイトの編集権を渡さない。
4. `mamela caps --site mamela.site.toml ./app` で差分を見る。`+` は境界の外にある能力で、終了コードは非ゼロ。`-` は宣言が使わない余分な能力で、上限を絞る候補になる。`mamela caps --write` は宣言側のロックだけを更新する。サイトの値をロックに持ち込まないよう、`--write` と `--site` は併用できない。
5. 設定を変えたら再計画する。承認済みの plan の適用時にも参照値と境界を照合する。境界を削除したり、ファイルを指定し忘れたりした場合も停止する。

`caps` が比較するのは [ADR 0021](adr/0021-capabilities-readable-from-code.md) の行である。プロバイダーの実効権限、全 API パラメーターやファイル本文の検査は別途必要である。削除できる対象と操作の制限、実行済みの操作や有効な revision への影響については [ADR 0024](adr/0024-portable-capabilities-and-boundaries.md) を参照。
