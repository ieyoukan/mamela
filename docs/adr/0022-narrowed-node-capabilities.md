# ADR 0022 — ロールの Pome には、main が node と種類を絞って渡す（`nodes.Nodes`）

- 状態: Proposed（2026-12-11）
- 日付: 2026-12-11
- 対象: ADR 0017（宣言を capability で書く）、0018（信用する Pome）、0019（既存の k3s クラスタ）。Mamela Pome 0.6.0、K3s Pome 0.3.0
- 前提: Emela 0.29.0。inner handler（handler member を実装する handler）は外の handler の `self` を参照できない（`[effect.handler]`）。

## 文脈

ADR 0018 で、信用した Pome には root の capability を渡し、main を 1 段で書く形にした。既存の k3s クラスタ（ADR 0019）の宣言は、今こうなっている。

```emel
home = K3s.Existing(name: "home", join: "https://k3s.example.internal:6443", servers: [s1, s2, s3], agents: [w1])
K3s.existing(nodes, home, K3s.release_pinned("v1.34.13+k3s1"))
K3s.existing_links(nodes, home, K3s.cli_links())
```

`K3s.existing` は root の `use Mamela.AnyNode` を受け取る。

- **main を読んでも、K3s の Pome が何をどこに宣言しうるかが分からない。** 型は「何でも」と言う。何を宣言するかを決めるのは K3s の Pome の中身で、それを保証するのは運用者が中身を固定すること（`[trusted_pomes]`）だけである。
- **K3s の Pome は、運用者が信用しなければならない。** K3s の版を上げるたびに `[trusted_pomes]` を書き直す（ADR 0018）。

運用者の要求は「capability はコードで保証する」こと、つまり、宣言を読めば、ロールの Pome がどの node のどの種類に触れうるかがちょうど分かり、それを宣言のリポジトリが絞って（決めて）渡せることである。

もう一つ、既存のクラスタの版上げの順番（ADR 0019 の 4 の 5）は、server・agent それぞれ「名前の順」だった。どれから上げるかは宣言に出ていない。

## 決定

### 1. `nodes.Nodes(nodes, kinds)` が、その node のその種類だけを宣言できる `use Mamela.SomeNodes` を開く

`AnyNode` に handler member `Nodes` を足す（Mamela Pome 0.6.0）。

```emel
with k3s = nodes.Nodes([s1, s2, s3, w1], ["NodeK3sExisting", "NodeK3sExistingLinks"]) {
  K3s.existing(k3s, home, K3s.release_pinned("v1.34.13+k3s1"))
  K3s.existing_links(k3s, home, K3s.cli_links())
}
```

| capability | 開き方 | 何を宣言できるか |
|---|---|---|
| `nodes.Nodes(nodes, kinds)` → `use Mamela.SomeNodes` | 名前つきの `with`（root から） | `nodes` のどれかに、`kinds` のどれかだけ。マシンの種類（`NodeFile` など）は渡せない |
| `Mamela.extend(some, node, kinds, \|ext\| ...)` → `use Mamela.Extension` | `SomeNodes` を受け取った Pome が、関数で開く | `node`（`some` の node）に、`kinds`（`some` の種類の一部）だけ |

- `SomeNodes` の操作は `nodes()`（main が書いた順）、`kinds()`、`on_node(node, kind, name, spec)`。
- ロールの Pome は、1 台ずつ `Mamela.extend` で `Extension` を開き、今までの `*_on(ext, ...)`（`K3s.existing_on` など）をそのまま使える。`extend` はさらに種類を絞れる（`K3s.existing` は各メンバーに `["NodeK3sExisting"]` だけを開く）。
- `Extension` を開く入口は、`SomeNodes` の handler member ではなく関数（`Mamela.extend`）にした。inner handler は外の handler の `self` を参照できないので、handler member の init は、どの grant から開かれたかを知れず、範囲を確かめられない。関数なら、`SomeNodes` の capability を受け取って確かめ、その操作を通して宣言する。
- **種類は main が文字列で書く。** `K3s.EXISTING_KINDS` のような Pome の定数を渡すと、Pome が自分に渡す範囲を決めることになる（ADR 0017 の 4 と同じ）。定数を使っても動くが、範囲を main だけで読めるのは文字列で書いたときである。
- **node も main が書く。** `Existing` の値から取る（`List.append(home.servers, home.agents)`）こともできるが、K3s の関数（`K3s.members(home)` のようなもの）からは取らない（Pome が範囲を決めることになる）。main で並べて書けば、範囲は 1 行で読める。

### 2. Emela の側で止める（defect）

Mamela Pome（運用者が固定する。ADR 0018）の handler が、宣言するたびに確かめる。

- `nodes.Nodes` に、マシンの種類（`MACHINE_KINDS`）がある: defect。
- `on_node` の kind が `kinds` にない、node が `nodes` にない、spec に `node` がある: defect。
- `Mamela.extend` の node が `some.nodes()` にない、種類が `some.kinds()` にない: defect。開いた `Extension` が、開いた種類の外を宣言する: defect。

メッセージは、main が何を書いたか（`nodes.Nodes([s1], ...)`）と、何が外れたかを言う。

### 3. Graph が grant を記録し、Go がもう一度確かめる（MAM-GRAPH-0112）

`Mamela.run` が書く Graph に、最上位の `grants` を足す（grant を開いたときだけ。開かない宣言の出力は 1 バイトも変わらない）。

```json
"grants": [{"kinds": ["NodeK3sExisting", "NodeK3sExistingLinks"],
            "nodes": ["s1", "s2", "s3", "w1"],
            "resources": ["NodeK3sExisting s1/k3s", "NodeK3sExistingLinks s1/k3s-links", ...]}]
```

`resources` は、その grant を通して宣言したリソース（`"Kind name"`）である。Go（`internal/graph`）は、評価の結果を読むときに確かめる。

| 確かめること | 違えば |
|---|---|
| `kinds` がノード拡張の種類で、マシンの種類（核の `NodePackage` など、linux 拡張の `NodeFile` など。`graph.Extension.Machine`）でない | MAM-GRAPH-0112（知らない種類は MAM-GRAPH-0005） |
| `nodes` が Graph のマシン | MAM-GRAPH-0103 |
| `resources` の各リソースが Graph にあり、マシンの上のもので、kind が `kinds` に、node が `nodes` にある | MAM-GRAPH-0112 |

- **grant は正規形と digest に入れない**（`contentFrom` と `Sources` と同じ、評価の証拠）。同じリソースを `nodes.Extend` で開いても `nodes.Nodes` で開いても、Graph は同じで、digest も同じである。`K3s.existing(nodes, ...)` から `nodes.Nodes` の形へ移すとき、digest が変わらないことで、何も変わらないことを確かめられる。plan とその承認は grant に依らない。DB から読み直した Graph には grant がない（評価のたびに確かめる）。
- ADR 0017 は「どの capability から来たかを Graph に載せる」案を、digest が変わることと、WASM の自己申告は信用できないことで退けた。ここでは、(a) digest は変わらない。(b) 記録を書くのは、ロールの Pome ではなく Mamela Pome の handler であり、Mamela Pome は運用者が固定する（`strict_pins`）。ロールの Pome が Graph に書けるのは、受け取った capability の操作を通したものだけで、stdout に直接書けば評価ごと拒否される（MAM-GRAPH-0009）。Go の確かめは、固定した Mamela Pome の記帳を、もう一度、別の実装で見る（二重の防御）。
- Go が確かめるのは、grant を通して宣言したと**記録された**ものである。`nodes.Extend` で main が開いた拡張の資源は grant に入らず、ここでは見ない（それは main が書いたもので、main は root を持つ）。
- `mamela eval` は、grant ごとに「どの種類を、どの node に、いくつ宣言したか」を示す。

### 4. root を受け取らない Pome は、信用しなくてよい（ADR 0018 の追記）

ADR 0018 は、root の名前（`AnyNode`、`AnyProvider`）を src に持つ Pome だけを信用の対象にした。`SomeNodes`・`Provided`・`Extension`・マシンの effect だけを受け取る Pome は、それを持たないので、`[trusted_pomes]` の行は要らない。

- その Pome が宣言できるのは、main が渡したものの中だけである。範囲は main に書かれ、Mamela Pome（固定したもの）と Go が確かめる。Pome の中身を `[replace]` で差し替えても、範囲は広がらない。
- 範囲の**中で**何をするか（どの版を宣言するか、どの順に並べるか）は、その Pome の中身が決める。plan が全部を示し、承認は今までどおり人がする。
- `mamela provider pin` は、そのような Pome の行を出さない。運用者が前の版（root を受け取っていた版）の行を残していれば、その行は今までどおり照合され（違えば MAM-PRV-0013）、メッセージと `mamela provider pin` は「その行は要らない。消してよい」と言う。
- 判定は今までどおり名前で行う。K3s Pome 0.3.0 は、root を受け取る関数を 1 つも持たない（`K3s.machine` も `SomeNodes` を受け取る）。1 つでも残すと、名前の検査で Pome ごと信用の対象になるからである。
- Mamela Pome 自身は、root を持ち、effect の意味を決めるので、今までどおり信用の対象である。

### 5. 既存のクラスタの版上げは、宣言した順に進む

- `NodeK3sExisting` の spec に `order`（整数、1 から）を足す。K3s Pome 0.3.0 は、`K3s.Existing` の `servers` を書いた順、続けて `agents` を書いた順の位置を書く。
- plan の順番（`k3sexisting.UpgradeOrder`）: server を先に 1 台ずつ、そのあと agent を 1 台ずつ、それぞれ `order` の順。順を決めるのは、この 1 つの関数だけで、版上げの順番待ち（MAM-PLAN-0124）、メンバーのマシンの再起動の順（agent が先、server が最後。それぞれ同じ順）、`mamela check` などの表示は、ここから読む。
- plan の注記（MAM-PLAN-0124）は「one member at a time: the servers s2, s1, s3, then the agent w1, in the declared order」と順番の全体を言い、版上げの変更の diff にも `order` として出る（承認する人が順番を見る）。
- **`order` は正規形と digest に入る**（plan を変えるので）。ない宣言（K3s 0.2）は、正規形も digest も前と同じで、順は今までどおり名前の順。注記がそう言い、hint が K3s 0.3.0 を勧める。
- 検査（MAM-GRAPH-0110、0106、0007）: 同じクラスタで `order` を持つメンバーと持たないメンバーが混ざる、同じ位置が 2 つ、agent が server より前、0、整数でない・`null`。位置が飛ぶのはよい（main が一部のメンバーを自分の拡張で宣言したとき）。
- server が先であることは、`order` に依らない（agent は server より新しい版にしない）。

### 6. K3s Pome 0.3.0

- `K3s.machine(k3s: use Mamela.SomeNodes, node, |r| ...)`、`K3s.existing(k3s: use Mamela.SomeNodes, cluster, release)`、`K3s.existing_links(k3s: use Mamela.SomeNodes, cluster, links)`。root を受け取らない。
- `K3s.machine_on(ext, ...)`、`K3s.existing_on(ext, ...)`、`K3s.existing_links_on(ext, ...)`（main が `nodes.Extend` で開いた拡張）は残る。
- クラスタのメンバーが main の渡した node にない、渡した種類がない: defect（K3s と Mamela Pome が言う）。
- 互換のない変更なので minor（0.2.2 → 0.3.0）。Mamela Pome 0.6.0 に依存する。

## 互換

- **Mamela Pome 0.6.0 は追加だけ。** `nodes.Machine`、`nodes.Extend`、`providers.Provider` とその型は変わらない。0.5.0 の宣言は、そのまま同じ Graph（同じ digest）になる。`Mamela.Graph` は opaque なので、フィールドを足しても使う側は変わらない。
- **Graph の形が変わる（minor）。** `grants` と `NodeK3sExisting` の `spec.order` を、この変更より前のバイナリは知らない member として断る（MAM-GRAPH-0003）。`nodes.Nodes` を使う宣言、K3s 0.3.0 を使う宣言の前に、Control Plane の `mamela` を上げる（[releasing](../releasing.md)）。使わない宣言は、古いバイナリでも読める。
- **K3s 0.2.x と Mamela 0.6.0:** K3s 0.2.2 は `v0.5.0` を要求するが、宣言が `v0.6.0` を要求すれば 0.6.0 でビルドされ（Emela は最も高い版を選ぶ）、`nodes.Extend` を使う K3s 0.2.x はそのまま動く。順は名前の順のまま。
- **K3s 0.3.0 へ移す:** 宣言の `K3s.existing(nodes, ...)` を `with k3s = nodes.Nodes([...], [...]) { K3s.existing(k3s, ...) }` に書き換える。Graph は `order` の分だけ変わる（`order` が加わる。plan の変更はない）。K3s の `[trusted_pomes]` の行を消す（残すなら新しい hash に）。

## 代わりに考えたもの

- **`SomeNodes` の handler member で `Extension` を開く:** inner handler は外の `self` を見られないので、範囲を確かめられない（決定 1）。
- **grant を digest に入れる:** grant だけの変更（同じリソース）で plan の承認が無効になり、移行を digest で確かめられなくなる。plan に影響しないので入れない。
- **リソースごとに、どの grant から来たかを書く（`"grant": 0`）:** すべての拡張の spec の形に触れる。grant の側に `resources` を書けば、リソースの形は変わらない。
- **すべての capability（`Machine`・`Extend` も）を Graph に記録し、Go が「すべての資源がどれかの範囲に入る」ことを確かめる:** すべての宣言の出力が変わり、古いバイナリが読めなくなる。root を持つ main が開いたものは、main を読めば分かる。ロールの Pome に渡す範囲だけを記録する。
- **K3s が `K3s.EXISTING_KINDS` を main に渡させる:** 動くが、範囲を Pome の定数が決める。docs は文字列で書く形を示す。
- **型で root を受け取る Pome を区別する:** ADR 0018 と同じ理由で、名前の検査のまま。

## 残る課題

- **provider の Pome:** mamela-proxmox の `Proxmox.site(providers, ...)` は root を受け取る（`site_on(p, ...)` もある）。Pome に root の関数が 1 つでも残る限り、名前の検査で信用の対象になる。provider の Pome も、root を受け取る関数を除けば信用は要らなくなる（provider のプログラムとカタログの固定〔ADR 0015〕は残る）。
- **`Node` は誰でも作れる値**（ADR 0017 の残る課題）。grant の node は main が書いた値なので、ここでは問題にならない。
- **`mamela check` が順番を示す:** `UpgradeOrder` を読む表示は、別の変更（拡張が順番の制約を述べる仕組み）で足す。
- **NodeK3s（Mamela が作るクラスタ）の順:** server は 1 台で、agent は名前の順のまま（MAM-PLAN-0116、0118）。
