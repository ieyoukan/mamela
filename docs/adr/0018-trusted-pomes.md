# ADR 0018 — root の capability を受け取る Pome は、運用者が中身を固定して信用する

- 状態: Proposed（2026-12-01）
- 日付: 2026-12-01
- 対象: ADR 0017（宣言を capability で書く）、0015（プロバイダーのプログラムとカタログの固定）、0012（mamelacd の信頼の範囲）
- 前提: Emela の `Pome.lock` は、依存の Pome ごとに中身の hash（`h1:...`）を持ち、`emela pome verify` が Pome のキャッシュをそれと照合する。Mamela は評価の前に verify する（MAM-EVAL-0103）。
- 追記: [ADR 0022](0022-narrowed-node-capabilities.md) で、ロールの Pome に root でなく `nodes.Nodes(nodes, kinds)`（`use Mamela.SomeNodes`）を渡す形を足した。root の名前を持たない Pome（K3s Pome 0.3.0 から）は `[trusted_pomes]` の行が要らない。残した行は照合され、`mamela provider pin` とメッセージが「要らない」と言う。

## 文脈

ADR 0017 では、Mamela の Pome の外へ root の capability（`AnyNode`、`AnyProvider`）を出さなかった。provider の Pome は信用できなかったからである。ADR 0015 が固定するのは provider のプログラムとカタログで、Pome の Emela の部分（型と関数）は宣言のツリーが選べる。PR が `[replace]` で src だけ差し替えても、固定の照合は通る。

そのため、main は provider ごとに 2 段で書いていた: `with p = providers.Provider("proxmox") { Proxmox.site(p, site(), |px| ...) }`。ロールの Pome（K3s）にも、main が種類を文字列で書いて渡していた。利用者からは「権限の管理がめんどう」と言われた。

もう一つ、ADR 0017 には穴があった。effect が何を意味するか（`Packages` が何を宣言するか）を決めているのは、Mamela の Pome そのものである。宣言のツリーが Mamela の Pome を `[replace]` で差し替えれば、型は嘘をつける。

## 決定

### 1. 信用する Pome を、運用者が `Pome.lock` の hash で固定する

`mamela.providers.toml` の先頭に `[trusted_pomes]` を書く。キーは Pome のソースのパス、値は、その版の中身の hash（`Pome.lock` の `hash`、`h1:...`）である。

```toml
strict_pins = true

[trusted_pomes]
"github.com/ieyoukan/mamela/pome/mamela" = "h1:..."
"github.com/ieyoukan/mamela/pome/k3s" = "h1:..."
"github.com/ieyoukan/mamela-proxmox/pome" = "h1:..."
```

- `mamela provider pin <宣言のディレクトリ>` が、root を受け取る Pome の行を出す（今の固定と比べて pinned、differs、not pinned）。運用者は Pome の src を読んでから写す。
- hash は Emela の仕組み（sumdb と `Pome.lock`）がそのまま守る。Mamela は自分で hash を計算しない。

### 2. Control Plane が plan のたびに確かめる

plan（`mamela plan`、`mamela api` の plan）は、評価のすぐ後、provider を起動する前に、宣言の依存（`[replace]` と `Pome.lock`）を調べる。

| 状況 | 結果 |
|---|---|
| `[trusted_pomes]` にある Pome が、`[replace]` のディレクトリから来る | 拒否（MAM-PRV-0013）。信用する Pome は `Pome.lock` から来る |
| `[trusted_pomes]` にある Pome の `Pome.lock` の hash が、固定と違う | 拒否（MAM-PRV-0013） |
| root の capability の名前（`AnyNode`、`AnyProvider`）を src に持つ Pome が、`[trusted_pomes]` にない | `strict_pins = true` なら拒否、なければ警告（MAM-PRV-0014）。ADR 0015 と同じ段階の踏み方 |
| root を受け取らない Pome（レシピの Pome） | 何もしない。受け取った狭い capability しか使えない（ADR 0017） |

- Mamela の Pome 自身も root の名前を持つので、`strict_pins` では信用の対象になる。これで effect の意味も、運用者が認めた版に固定される。
- root を受け取るかどうかは、src の名前で見る（コメントの外）。型の推論はしない。名前を隠した Pome は見逃しうるが、その Pome に root を渡すのは main で、main の呼び出し（`Evil.foo(providers, ...)`）は PR に出る。信用する Pome は、固定する前に人が読む。
- `mamela eval` と `mamela check` は運用者の設定を読まない（書いているときの道具）ので、この検査をしない。

### 3. 信用した Pome には root を渡す（1 段で書く）

```emel
fn main() {
  Mamela.run(|nodes, providers| {
    Proxmox.site(providers, site(), |px| {              // Proxmox の Pome が自分の provider を開く
      with web = nodes.Machine(px.named_lxc("aduki", ct)) {
        nginx(web)
      }
    })
  })
}
```

- provider の Pome の範囲の関数（生成する `provider`、手で書く `Proxmox.site`、`Aws.boundary`）は `providers: use Mamela.AnyProvider` を受け取り、自分の名前（`PROVIDER`）で `providers.Provider(...)` を開く。main は provider の名前を書かないので、綴りの誤りもなくなる。
- ロールの Pome（`K3s.machine(nodes, node, |k3s| ...)`）は `nodes` を受け取り、自分の種類で `nodes.Extend(node, KINDS)` を開く。
- `mamela import terraform` が書く `imported(providers)` も同じ。
- レシピには、今までどおり狭い capability だけを渡す。信用しない Pome には root を渡さない。必要なら main が `providers.Provider(name)` と `nodes.Extend(node, kinds)` で絞ってから渡す（ADR 0017 の形は残る）。

### 4. 小さな宣言は main に直接書く

型を書くのはレシピを分けるときだけである。main の中で `with m = nodes.Machine(node) { m.package("nginx") }` と書けば、型は推論され、何も書かなくてよい。docs と examples は、小さな宣言では main に直接書く形を先に示し、レシピに分けるのは使い回すとき・他人に渡すときとする。

### 5. provider の effect は、権限の群でまとめてよい

生成する `Kinds` は種類ごとの effect のまま（manifest の操作と一対一）。手で書く API は、権限の違いが大きいところだけを分けた群の effect にしてよい（AWS: Network、Compute、Containers、Logs、Iam。IAM は分ける）。レシピの型は 1〜2 個になる。種類ごとの細かい権限は、群の effect のコメントと `mamela eval` で見る。

## 結果

- main の段が 1 つ減り、provider の名前とロールの種類を main が書かなくなる。
- 運用者が信用する Pome を固定するまでは警告が出る（`strict_pins` で拒否）。宣言のリポジトリの PR が Mamela の Pome や provider の Pome の中身を変えることは、固定があれば plan の前に止まる。
- Pome の版を上げるたびに、運用者は `mamela provider pin` で hash を写す（ADR 0015 のプログラムとカタログと同じ）。
- 開発中の `[replace]` は信用できない。examples は警告つきで plan できるが、`strict_pins` では拒否される。

## 代わりに考えたもの

- **Pome の中身を Mamela が自分で hash にする:** `[replace]` のディレクトリも固定できるが、Emela の `h1` と二重になり、sumdb の保証も使えない。`Pome.lock` の hash を使う。
- **root を受け取る Pome を型で区別する:** Emela には、関数を定義したモジュールで capability を制限する仕組みがない。名前の検査と、main の PR のレビューに任せる。
- **2 段のまま（ADR 0017）:** 信用しない Pome のための形として残す。
