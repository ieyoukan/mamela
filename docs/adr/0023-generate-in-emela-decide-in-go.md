# ADR 0023 — 生成は Emela、判断は Go：core を Emela に寄せる範囲と、Go の runtime との境界

- 状態: Proposed（2026-12-16）
- 日付: 2026-12-16
- 対象: ADR 0002（プロバイダーの契約）、0006（core はインフラを知らない）、0017（宣言を capability で書く）、0018（信用する Pome）。K3s Pome 0.3.1（`K3s.Helm`）
- 前提: Emela 0.29.1。宣言の WASM の import は `wasi:cli/{stdout,stderr,exit,types}@0.3.0` だけで、stdin を読めない（`SystemStdin` は WASM で使えない。ADR 0002 の残る課題）。

## 文脈

[pkgs.emela.dev](https://pkgs.emela.dev/) の Pome で Go の依存を減らせないか、という問いから始まった。go.mod の直接の依存は、どれも Pome では置き換えられない。

| Go の依存 | 使い道 | 近い Pome | 置き換えられない理由 |
|---|---|---|---|
| `BurntSushi/toml` | ホストが `mamela.site.toml`、`toolchain.lock`、`Pome.toml`、`mamela.providers.toml` を読む | `x/toml` | 設定を読むたびに emela と wasmtime が要る。`toolchain.lock` はツールチェーンを入れる前に読む。mamelet にも WASM の実行環境が要る |
| `aws-sdk-go-v2` | ホストが外部 provider の要求に SigV4 で署名する | `x/hash`（HMAC-SHA256） | 署名を Emela に移すと、秘密鍵を provider のプログラムに渡すことになる（ADR 0012 の 6） |
| `golang.org/x/sys` | `openat`、`fstatat`、`O_NOFOLLOW` | なし | Pome はシステムコールを呼べない |
| `modernc.org/sqlite` | Control Plane と mamelacd の状態 | `x/sql` | Emela の SQL の interface で、ホストの SQLite の代わりにならない（ADR 0001） |

一方で、「Emela に移す」ことを依存の置き換えに限らず、**処理を移す**ことと見ると、移せるものは多い。リソースの型定義と依存関係の構築は、すでに Emela にある（Graph ABI）。AGENTS.md が禁じているのは、利用者の Emela がインフラを**実行する**ことで、純粋な**生成**を Emela に置くことではない。ただし AGENTS.md は planning を Go で行う前提で書かれており、どこまで Emela に寄せるかの線を引いていない。この ADR がその線を引く。

## 決定

### 1. 線引き：宣言の入力だけで決まる生成は Emela、観測・承認・権限の判断は Go

Go から Emela に移す生成処理は、**宣言の入力だけで結果が決まり、値を返す純粋な関数**にする。その値を受け取り、渡された範囲の effect で宣言するのがレシピと provider の handler である（ADR 0016 §7、0017、0022）。観測した実状態に依存するもの、承認の対象を決めるもの、権限を確かめるものは Go に残す。

| 処理 | 置き場所 | 条件 |
|---|---|---|
| YAML の生成（k3s の manifest、設定ファイル） | Emela | 2 のとおり、既存の kind の内容として渡す |
| JSON の生成 | Emela | 同上。Graph そのものはすでに Emela（`x/json`） |
| リソースの型定義 | Emela | 既存（Pome の型）。Go は Graph を厳格に読み、もう一度検証する |
| 依存関係の構築（`after`） | Emela | 既存（ADR 0007）。参照と循環は Go が確かめる（MAM-GRAPH-0103、0108） |
| IAM Policy の生成 | Emela（provider の Pome） | 生成は Emela、何を許すかの検査は Go（カタログ、ADR 0007・0008）。3 のとおり |
| 純粋な差分計算 | 当面 Go | 4 の条件がそろうまで移さない |
| 実行計画の生成 | Go | 削除・所有権・ポリシー・承認の digest は Go が決める |
| Proxmox などの API の実行 | provider のプログラム | 利用者の Emela からは実行しない（AGENTS.md、ADR 0006） |
| apt・systemctl などの固定コマンドの実行 | mamelet | 利用者の Emela からは実行しない |
| 最終的な権限の検証 | Go | 信頼するホストに残す |

### 2. 生成したものは、既存の effect と kind を通す

生成する関数は、文字列やデータを返すだけで、何も宣言しない。宣言はその値を既存の effect（`K3s.Manifests.manifest` など）に渡す。

- Graph、plan、Mamela の検査は、同じ内容を手で書いたときと同じになる。Go 側に変更は要らず、生成器が増えても信頼の範囲は増えない。
- 生成する関数の Pome には、「手で書いた同じ内容と同じ Graph になる」テストを置く（K3s の `the_graph_is_that_of_the_hand_written_manifest`）。
- Go が中身を解釈しないもの（manifest の本文）は、今までどおり plan に全文を出し、変わるたびに承認を求める。生成によって plan で見えるものが減ってはならない。

### 3. Go は、生成器が正しいことを安全の判断の前提にしない

宣言のツリーは `[replace]` で Pome を差し替えられる。生成器が嘘をついても安全が崩れないように、判断は Go に残す。

- IAM Policy なら、生成した Policy で何ができるかは、カタログと値の許可リストで Go が確かめる。生成器の型を信じて省かない。
- 生成の意味を運用者が固定したいとき（effect の意味を決める Pome など）は、ADR 0018 の `[trusted_pomes]` で固定する。純粋な生成器（`K3s.Helm`）は root を受け取らないので、信用しなくてよい。

### 4. planner と差分計算を Emela に移すのは、次の条件がそろってから

差分計算は決定的な純粋関数で、WASM の決定性とも相性がよい。それでも今は移さない。次の 3 つがそろうまで待つ。

1. **入力の経路:** 観測した実状態を planner に型付きで渡す経路が要る。Emela 0.29 の WASM は stdin を読めない。値をソースに埋め込んでビルドし直す方法は、評価のたびのビルドと、入力のエスケープの誤りを招くので採らない。Emela の WASM で stdin（または同等の入力）が使えるようになってから設計する。
2. **利用者のコードと分ける:** 同じ WASM で動かすと、宣言が plan を偽造できる。planner は Mamela 自身の WASM として、digest を固定してバイナリに同梱し、利用者のコードとはリンクしない。
3. **判断は Go に残す:** 削除（ADR 0013）、所有権、ポリシー、承認の digest は、Emela の planner の出力を Go がもう一度確かめる。安全に関わる部分は二重に実装することになるので、移して得をするのは、安全に関わらない差分の表示や分類に限られる。その費用と得を、移す前に比べる。

### 5. 構成の方向：Go は runtime、Emela は宣言の core

目指す形は次のとおり。今はディレクトリを動かさない（Go のパッケージの移動は、得るものが少なく、作業中の変更とぶつかる）。

| 層 | 言語 | 今の場所 |
|---|---|---|
| runtime：WASM の実行と import の検査 | Go | `internal/evaluate`、`internal/component` |
| runtime：provider と mamelet との通信 | Go | `internal/provider`、`internal/mamelet` |
| runtime：状態と操作の記録 | Go | `internal/store`、`internal/state`、`internal/reconcile` |
| runtime：安全の判断 | Go | `internal/policy`、`internal/plan`、`internal/graph`（検証） |
| core：リソース、Graph、capability | Emela | `pome/mamela` |
| core：ロールと生成 | Emela | `pome/k3s`（`K3s.Helm`） |
| core：planner | （4 の条件待ち） | `internal/plan` |
| cmd | Go | `cmd/mamela`、`cmd/mamelet`、`cmd/mamelacd` |

分野ごとの Pome（compute、network、identity、storage、access）は、この ADR では決めない。今は provider ごとの Pome（ADR 0006）で、分野で抽象化すると、provider の差（Proxmox の LXC と EC2）を最小公倍数に丸めることになりやすい。別の ADR で、利用者の宣言の例から決める。

### 6. go.mod の依存は、この方針では減らない

toml、sqlite、x/sys は runtime に残る。依存数を減らすことだけを理由に署名などを再実装しない。`aws-sdk-go-v2` と `smithy-go` は、SigV4 を Go の標準ライブラリ（`crypto/hmac`、`crypto/sha256`）で書き直せば外せる。これは Pome と関係のない別の変更とする。

### 7. 受け入れたら AGENTS.md に足すこと

> Emela may hold pure generation that depends only on the declaration's inputs (YAML, JSON, IAM policy documents, resource types, dependencies). Its output goes through existing effects and kinds, and Go never relies on a generator's correctness for a safety decision. Diffing and planning stay in Go until ADR 0023's conditions hold.

## PoC：K3s Pome 0.3.1 の `K3s.Helm`

`pome/k3s/src/helm.emel` に、k3s の HelmChart（helm.cattle.io/v1）の YAML を `x/yaml` v0.2.1 で書く `Helm.manifest(chart)`、`Helm.manifest_with(chart, values)` を置いた。values は `derive Encode` の record（または `Std.Dynamic.Dynamic`）で渡す。`examples/k3s-helm` は Argo CD のチャートを宣言し、`scripts/check.sh` が 2 回評価する。

```emel
import K3s.Helm

r.manifest("argocd", Helm.manifest_with(
  Helm.Chart(name: "argo-cd", repo: "https://argoproj.github.io/argo-helm", chart: "argo-cd",
    version: "7.7.0", target_namespace: "argocd", create_namespace: True),
  ArgoValues(crds: Crds(install: True, keep: True)),
))
```

わかったこと:

- **Go の変更は 0 行。** Graph は手で書いた manifest と同じで（テストで確かめた）、WASM の import も許可の範囲から増えない（`mamela eval` が `wasi:cli/{exit,stderr,stdout,types}` だけと表示する）。2 回の評価の digest も同じ。
- **出力は決定的。** `Map` がキーを整列するので、同じ引数から同じバイト列になる。HelmChart のキーの順（`apiVersion`、`kind`、`metadata`、`spec`）は整列でもそのまま読める。
- **plan の読みやすさに課題がある。** `x/yaml` は複数行の文字列を `"...\n..."` の 1 行で書く。`valuesContent` が長いと、plan で値が読みにくい。ブロック形式（`|`）で書く機能を `x/yaml` に提案する。また、`:` を含む URL は引用符で囲まれる（YAML としては正しい）。
- **キーの名前。** `derive Encode` は record のフィールド名をそのままキーにする。camelCase のフィールド名（`imageTag`）は書ける。識別子にならないキー（`app.kubernetes.io/name`、`-` を含むもの）は record で書けないので、`Std.Dynamic.Dynamic` で書く。
- **依存。** K3s を使う宣言は、`x/yaml` と `x/base64` v0.1.3（v0.1.1 から上がる）を引き込む。`x/yaml` v0.2.1 は Emela 0.29.1 で古い guard の書き方の警告（W1401）を出すが、ビルドは通る。
- **名前の衝突。** `x/dynamic` の `Dynamic` と `Std.Dynamic` は別の型で、Emela には import の別名がない。そのため生成器は別のモジュール（`K3s.Helm`）に置いた。Mamela の Pome が `Std.Json`・`Std.Dynamic` に移るまでは、生成器は別モジュールに置く。

### 何が固定されるか

[Helm の version](https://helm.sh/docs/helm/helm_install/) には範囲指定もある。この生成器では `7.7.0` や `7.7.0-rc.1` の形だけを受け付け、values はマッピングに限る。承認の対象は宣言した manifest の本文である。チャートのアーカイブの内容や配布元の信頼性まで保証するには、別途検証が要る。values は plan に表示されるので秘密を含めない。

## 互換

K3s Pome 0.3.1 は追加だけ（patch）。Graph の形は変わらず、Mamela のバイナリの変更も要らない。

## 代わりに考えたもの

- **go.mod の依存を Pome で置き換える:** 文脈の表のとおり、どれも runtime の処理を WASM に出すことになる。採らない。
- **YAML を Go で生成する kind を足す（`NodeK3sHelmChart`）:** 型で検証できる利点はあるが、HelmChart のフィールドが増えるたびに Go とバイナリの版を上げることになる。k3s が適用する manifest は、もとから Go が解釈しない本文として扱っている。採らない。
- **planner を今 Emela に移す:** 4 の入力の経路がない。

## 実装の追加（2026-12-17）

- [Apt と Systemd](../design/emela-node-recipes.md) は入力から設定を生成し、既存の effect を通して宣言する。APT の deb822 ひな形はレビュー済みの出力だけを Go のバイナリに含める。systemd の unit は手書きのリソースと同様に plan で確認する。
- [アプリの権限案](../../examples/grants) は S3 のバケットポリシーと Cloud Storage の binding を生成する。検証用の出力は Graph から分離し、固定した期待値に一致した場合だけ書き出す。IAM 操作を許可する kind や権限を追加しない。
- [ADR 0024](0024-portable-capabilities-and-boundaries.md) で共通の Compute レシピ、プロバイダーごとの変換、管理者が設定する上限を提案した。

## 残る課題

- `x/yaml` に複数行の文字列をブロック形式で書く機能を提案する（plan の読みやすさ）。
- 実際に IAM Policy を管理する provider の契約。主体と対象、許可の拡大と失効を Go とカタログで検査できる範囲を決める。
- Emela の WASM で stdin が使えるようになったら、4 を見直す。
- Compute 以外の共通化の範囲は、実際のレシピで必要な機能と拒否条件から決める。
