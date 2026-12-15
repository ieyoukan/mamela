# Emela / WASM 評価経路 — ステップ 0 の記録

> 2026-11-08、emela 0.27.0 / Wasmtime 49.0.5 / Go 1.27 / macOS arm64 で確認。
> 再現: `scripts/install-toolchain.sh && scripts/check.sh`

## 結論

Emela → WASM → Go の経路は、**副作用なしで、決定的に**動く。同じソースから 2 回評価して、Graph の digest も `main.wasm` の digest も一致した。

## 使い方

~~~bash
scripts/install-toolchain.sh          # .tools/bin に emela と wasmtime（sha256 固定）
go run ./cmd/mamela eval --twice examples/homelab
go run ./cmd/mamela eval --json examples/homelab | jq .
~~~

## 分かったこと

### Emela 0.27

| 事柄 | 内容 | 対応 |
|---|---|---|
| ホストとの関数呼び出し | ユーザーの `@export` / `@external` は WASM でコンパイルエラー | stdout に JSON 1 文書を書く方式（[graph-schema.md](graph-schema.md)） |
| JSON | std にない。`x/json` は v0.3.1 で 0.27 に対応した（v0.3.0 は `fn(x) { }` 形式の無名関数が E0148 でコンパイルできない） | `x/json` v0.3.1 を使う。それまで持っていた同じ形式の書き出しと Graph の digest は同じ |
| 無名関数 | `|x| body` で書く | — |
| `escape` | 予約語（エラー処理の構文）。関数名に使えない | — |
| `++` | 文字列連結の演算子はない | `String.concat` / `List.join` |
| 依存の名前解決 | 依存先の型を使うには、自分の `[dependencies]` に直接書く必要がある | — |
| `emela fmt` | 1 回目と 2 回目で結果が変わることがある（揃え位置が往復する） | 2 回かけてから `--check`。upstream に報告候補 |

### Emela 0.29（2026-12-01 に上げた）

0.27.0 から 0.29.0 に上げ、`scripts/check.sh` がそのまま通った。`examples/homelab` の Graph の digest も変わらない。

| 事柄 | 内容 | 対応 |
|---|---|---|
| WASM とホスト | 変わらない。import は `wasi:cli/{exit,stderr,stdout,types}@0.3.0`。ユーザーの `@export` / `@external` は WASM でコンパイルエラー。`SystemStdin`（0.28 で入った）は WASM でまだ使えない | stdout に JSON 1 文書のまま |
| `emela --version` | 0.27.1 から `0.29.0+22e4931` のように build の commit が付く | 版の照合では `+` 以降を見ない。実行ファイルは sha256 で固定している |
| JSON | 0.28 で `Std.Dynamic`・`Std.Json` が std に入り、`derive Encode, Decode` が書ける。`Json.to_string` は `x/json` と同じく空白なし、キーは Map の順。derive した Encode はフィールド名をそのまま書き（`memory_mib`）、`None` のフィールドはキーごと省く | まだ `x/json` を使う。移るのは Pome の API（`X.Dynamic` を受け取る関数）を変えるので、Pome の新しい版で行う |
| `use E` を式に書く | 非推奨（W4401）。**0.30 でコンパイルエラーになる。** 公開済みの Mamela Pome（0.4.2 まで）と K3s Pome（0.1.2 まで）は `(use Console).print_line(...)` を使っているので、0.30 ではビルドできない | 0.30 に上げる前に、`console <- Console`（effect alias、0.29）で書いた Pome の版を出す。Mamela Pome 0.5.0（未公開）はそう書いた（ADR 0017）。K3s Pome は 0.2.0 で直す |
| capability（`use E`） | 0.29.0 では、関数の引数の型に capability を書け（`use A + B`）、handler member（名前つきでしか開けない handler）と effect alias も使える。型の別名（`type X = use A + B`）は書けない（E1204）。0.29.0 には、複数の effect の capability を、より少ない effect を取る handler の init に渡すと、`emela check` は通り、build が場所の出ない内部エラー（monomorphisation）になるバグがある。関数の引数に渡して狭めるのは動く | 宣言の API に使う（Mamela Pome 0.5.0、ADR 0017）。API は handler の init に 1 つの effect の capability だけを渡す形にした。評価はこの内部エラーに、レシピを関数で書くよう hint を付ける（MAM-EVAL-0101） |
| 依存の Pome | `x/json` などが `emela = "0.27.0"` なので、W2301（別の版向けに書かれた Pome）が出る。ビルドはされる | 公開済みの `pome/mamela`（0.4.2 まで）・`pome/k3s`（0.1.2 まで）は `emela = "0.27.0"` のまま（中身を変えると版を上げる必要がある）。Mamela Pome 0.5.0 から `emela = "0.29.0"` |

### WASM コンポーネントの import

- 実際の import は `wasi:cli/{exit,stderr,stdout,types}@0.3.0`。spec は `types` に触れていないが、中身は `error-code` 列挙だけで関数はない。
- `Std.Env` / `Std.Random` / `Std.Clock` を使うと、それぞれ `wasi:cli/environment` / `wasi:random/random` / `wasi:clocks/system-clock` が増える。
- **Wasmtime はこれらを普通に提供するので、import 検査がなければ非決定的な評価がそのまま動く。** import 検査は決定性の担保として必須。

### Wasmtime 49 での制限と、止まり方

| 状況 | Wasmtime の挙動 | Mamela の判定 |
|---|---|---|
| 時間切れ（`-W timeout`） | 終了コード 134、stderr に `wasm trap: interrupt` | `MAM-EVAL-0303` |
| メモリ上限（`-W max-memory-size`） | 終了コード 134、stderr に `emela: out of memory` | `MAM-EVAL-0304` |
| stdout の出しすぎ | 制限なしだと 3 秒で 1.29 GB 出た | Go 側で上限に達したらプロセスを止める（`MAM-EVAL-0305`） |
| Emela の error | 終了コード 1、`error: ...` | `MAM-EVAL-0301` |
| Emela の defect | 終了コード 101、`defect: ...` | `MAM-EVAL-0302` |

### オフラインビルド

- `EMELA_POMEPROXY=off` で取得を止め、`EMELA_POME_CACHE` に事前取得した依存だけを使える。キャッシュにない依存は `nowhere to get it from (EMELA_POMEPROXY)` でビルドが失敗する。
- `[replace]` でパス指定した依存（`pome/mamela`）は lock に hash が載らない。公開して lock で固定するまでは、リポジトリ内のソースそのものが正。
- **`emela build` はキャッシュの中身を lock の hash と照合しない。** `x/json` の `write.emel` を書き換えたキャッシュでも、エラーなくビルドされた（WASM の digest だけが変わる）。照合するのは `emela pome verify` で、`h1:… in the cache, h1:… in Pome.lock` と違いを示して失敗する。評価器はビルドの前に必ず verify する（`MAM-EVAL-0103`）。
- `emela pome verify` はキャッシュにある依存だけを照合し、キャッシュにない依存は成功扱いにする（欠けた依存はビルドが失敗するので、両方を合わせて使う）。`[pome]` のない Pome.toml には失敗するので、lock に依存が載っているときだけ実行する。

### Go 1.27

- `encoding/json/v2` が標準で使える。重複キー、未知のメンバー（`RejectUnknownMembers`）、小数・指数表記の整数、不正な UTF-8、末尾のデータをすべて拒否できる。

## 残る課題

- emela コンパイラはネイティブに動き、サンドボックスの外にある。悪意あるソースに対しては、コンテナや専用ユーザーでのビルドが必要。
- fuel（命令数）による制限は使っていない。時間制限で足りているが、マシンの速さに依存しない制限が要るなら検討する。
- Linux arm64 向けの emela バイナリは公開されていない（macOS arm64 と Linux x86_64 のみ）。

## Emela 0.29.1

2026-12-15 に評価器の固定版を 0.29.1 に上げた。公開済みの Pome の
`emela = "0.29.0"` はそのまま使える。Control Plane のバイナリを更新する際は
同じ版の `mamela toolchain install` で専用のディレクトリに用意し、
`MAMELA_TOOLCHAIN_DIR` とバイナリを一緒に切り替える。切り戻しも両方を戻す。
`mamela toolchain status` で固定値と照合できる。

0.29.1 でも複数の effect を持つ capability を、より少ない effect を受け取る
handler の init に直接渡すと、型検査を通った後のビルドで失敗する場合がある。
公開版での回避策は、先に引数の型を絞った関数を呼んでその中で handler を開くこと。
