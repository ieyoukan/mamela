# ADR 0017 — 宣言を capability で書く

- 状態: Proposed（2026-12-01）
- 日付: 2026-12-01
- 対象: Mamela Pome（0.5.0）、K3s Pome（0.2.0）、provider の Pome（`mamela provider pome` が生成する部分と、手で書く部分）、`mamela provider new` の雛形、`mamela import terraform` が書く宣言、examples、宣言のリポジトリ
- 前提: Emela 0.29.0。使う機能は capability の型 `use E`、一つの handler が複数の effect を実装すること、handler member（名前つきでしか開けない handler）、handler のフィールドに持つ capability、effect alias `x <- E`、opaque な型。
- 互換: **破壊的変更。** `Graph |>` で組み立てる API はなくなる。Graph の JSON（`mamela-graph/v1`、`v2`）は変わらないので、Go の側は変わらない。
- レビュー: 「何が動くか」「権限が分かるか」「一般の利用者（AWS など）に通用するか」の 3 つの観点で、案をレビューした。指摘を受けて直した点は、各節に書く。
- 追記: [ADR 0018](0018-trusted-pomes.md) で、運用者が中身を固定した（信用した）Pome には root の capability を渡し、main を 1 段で書く形にした（`Proxmox.site(providers, site(), |px| ...)`、`K3s.machine(nodes, node, |k3s| ...)`）。この ADR の 2 段の形（`providers.Provider(name)`、`nodes.Extend(node, kinds)` を main が開いて渡す）は、信用しない Pome のための形として残る。
- 追記: [ADR 0022](0022-narrowed-node-capabilities.md) で、ロールの Pome には main が `nodes.Nodes(nodes, kinds)` で node と種類を絞って渡す形を足した（`use Mamela.SomeNodes`。Mamela Pome 0.6.0、K3s Pome 0.3.0）。範囲は main に書かれ、Mamela Pome と Go（Graph の `grants`、MAM-GRAPH-0112）が確かめるので、その Pome は信用しなくてよい。

## 文脈

今の宣言は、純粋な値 `Mamela.Graph` を関数でつないで組み立てる。

```emel
Mamela.empty()
  |> Proxmox.named_lxc(site(), "aduki", ct)
  |> Mamela.package(node, "nginx")
  |> nginx_recipe(node)          # Graph -> Graph
```

`Graph` を受け取った関数は、どのノードにも、どの種類の資源も足せる。レシピの型 `fn(Graph) -> Graph` は、それが何を宣言するかを何も言わない。他人の Pome のレシピや、AI が書いた関数を読むときは、本体を全部読むしかない。

ADR 0011 の目標は「書いているときに分かる」ことである。何を作るか、何を変えるか、何の権限が要るかを、plan の前に知りたい。Emela 0.28〜0.29 で入った capability（`use E`）を使うと、関数の型に「呼べる操作」が載る。`use A + B` を受け取った関数は A と B の操作しか呼べず（E4401、E4403）、作った `with` の外へは持ち出せない（E4405）。

## 決定

### 1. 宣言の形

```emel
fn main() {
  Mamela.run(|nodes, providers| {
    with p = providers.Provider("proxmox") {         # main が provider を一つ選んで渡す
      Proxmox.site(p, site(), |px| {
        with web = nodes.Machine(px.named_lxc("aduki", lxc())) {   # そのノードだけ
          web.package("nginx")
          nginx = Mamela.running(web, "nginx")
          nginx_site(web, nginx)                     # use Mamela.Files だけ受け取る
        }
      })
    }
  })
}

fn nginx_site(m: use Mamela.Files, nginx: Mamela.Service) {
  m.file_from(Mamela.FileFrom(check: Some(Mamela.Nginx), reload: [nginx], ..Mamela.file_from_of(...)))
}
```

- `Mamela.run` は二つの root の capability を本体に渡す。本体が終わると、Graph を 1 文書として stdout に書く。stdout への書き出しは `Mamela.run` が自分で用意するので、宣言の側は `SystemConsole` を開かない。
- root の capability は、Mamela の Pome の外に出さない。main はそれを使って範囲の狭い capability を開き、レシピや Pome にはそちらを渡す。
- `Mamela.run`（と、テスト用の `Mamela.declare`）の本体は、受け取った capability のほかに effect を使わない（`uses {}`。2 回目のレビューの指摘）。そのため、レシピが入れ子の `Mamela.declare` を開き、そこで作った `Service` や handle を、State や外の capability を通して外の宣言に持ち出すことはできない（E4301）。代償として、関数の値として受け取ったレシピを本体で呼ぶことはできない（`uses { any }` になる）。レシピは名前のある関数として呼ぶ。

| capability | 開き方 | 何を宣言できるか |
|---|---|---|
| `nodes: use Mamela.AnyNode` | `Mamela.run` が渡す | 自分では何も宣言しない。下の二つを開くだけ |
| `nodes.Machine(node)` | 名前つきの `with` | そのノードだけに、下の 2 の種類 |
| `nodes.Extend(node, kinds)` | 名前つきの `with` | そのノードだけに、main が書いた種類だけ（ロールの Pome 用。K3s）。`Machine` の種類（NodeFile など）は書けない。spec に `node` を書くと defect |
| `providers: use Mamela.AnyProvider` | `Mamela.run` が渡す | 自分では何も宣言しない。下を開くだけ |
| `providers.Provider(name)` | 名前つきの `with` | その provider の資源だけ（provider の Pome に渡す） |
| provider の Pome の範囲（`Kv.provider(p, \|kv\| ...)`、`Proxmox.site(p, site, \|px\| ...)`） | Pome の関数 | その provider の、種類ごとの effect（3） |

**名前つきでしか開けないようにする（レビューの指摘）。** 名前なしの `with H { ... }` は、その effect を名前で提供する。すると引数のない関数でも、`f <- Mamela.Files` と書けば使えてしまい、型（ソースに書いた型）には何も出ない。

- `Machine` と `Extend` は root の effect の handler member にする。handler member は `x = c.M(...)` の形でしか開けない。
- provider とロールの Pome は、handler を pub にせず、範囲を作る関数（`Kv.provider(p, |kv| ...)`）の中で名前つきで開く。
- これで、名前から使う effect は main まで届かず、コンパイルで止まる（E4301）。

### 2. ノードの種類は、種類ごとに effect を分ける

`Machine` は、組み込みの種類ごとに一つの effect を実装する。レシピは要るものだけを型に書く。

| effect | 操作 | 種類 | plan の操作と、何が決めるか | 隠れた波及 |
|---|---|---|---|---|
| `Packages` | `package(name)` | NodePackage | install-package。origin は policy の `allowedAptOrigins`（外れれば拒否）。いつも承認 | maintainer script は root で動く。Debian は入れたサービスをすぐ起動する |
| `Services` | `service(name, enabled, running)` → `Service`、`unit(name)` → `Service` | NodeService | start は `autoStartServices` にあれば自動、ほかは承認 | — |
| `Files` | `file(File)`、`file_from(FileFrom)` | NodeFile | いつも承認（全文を plan に出す） | 書いたあと check、reload、restart。`/etc/cron.d` などに書けば root と同じ |
| `Artifacts` | `artifact(Artifact)` | NodeArtifact | いつも承認（URL と sha256） | 中身を読めないバイナリ。restart |
| `Users` | `user(User)` | NodeUser | いつも承認（鍵の指紋） | `groups: ["sudo"]` と SSH の鍵は、ログインと root への道 |
| `AptRepos` | `apt_repo(AptRepo)` | NodeAptRepo | いつも承認 | 版の高いパッケージは、ほかの origin のものも置き換わりうる |
| `AptUpgrades` | `apt_upgrades(origins)` | NodeAptUpgrades | いつも承認（変更集合） | maintainer script がサービスを再起動しうる |
| `Mamelet` | `mamelet(version, sha256)` | NodeMamelet | いつも承認、1 台ずつ | — |

- 分けるのは「危険の大きさ」ではなく、**種類（plan の操作の種類）**である。ほとんどの effect は、それ一つでそのノードの root と同じことができる。型が言うのは「このレシピは何の種類を宣言するか」であり、「安全か」ではない。
- **再起動するサービスは handle で指す（レビューの指摘）。** `File` と `FileFrom` の `restart`・`reload`、`Artifact` の `restart` は `List[Mamela.Service]` である。`Service` は opaque な型で、`Services` の操作（`service`、`unit`）か `Mamela.running` しか作れない。`use Files` だけを受け取ったレシピは、自分では再起動するサービスを選べない。選ぶには、handle を引数で受け取る（型に出る）か、`Services` を受け取る。別のノードの handle は defect になる。入れ子の `Mamela.declare` で handle を作って持ち出す道は、本体の `uses {}` で塞いでいる（1）。
- よく使う組み合わせは関数で出す（`Mamela.running(m: use Services, name) -> Service`、`Mamela.systemd_service(m: use Files + Services, name, unit) -> Service`、`Mamela.system_user(m: use Users, name)`、`Mamela.debian_security_upgrades(m: use AptUpgrades)`）。関数の型に要る effect が出る。

### 3. provider の Pome

- `providers.Provider(name)` は `use Mamela.Provided` を開く。`Provided` の操作 `provided(kind, name, spec, after)` は provider を名指せないので、受け取った Pome はほかの provider の資源を宣言できない（レビューの指摘: ADR 0015 が固定するのは provider のプログラムとカタログで、Emela の部分ではない。provider の Pome に root を渡さない）。
- **生成する部分:** `mamela provider pome` は、種類ごとに次を書く。
  - spec の型（`AwsVpc`）
  - 宣言の結果の handle（`AwsVpcRef`、opaque）
  - 一つの操作を持つ effect（`AwsVpcs`、`fn aws_vpc(r: AwsVpc) -> AwsVpcRef`）
  - それらをすべて実装する handler（pub でない）と、範囲を作る関数 `provider(p, |aws| ...)`
- **参照は handle で書く（レビューの指摘）。** 参照するフィールドの型は、参照される種類の handle である（`AwsSubnet(vpc: AwsVpcRef, ...)`）。handle は宣言の操作しか返さず、作ることはできない（E2105）。レシピが参照できるのは、自分で宣言した物か、引数で受け取った handle だけである（型に出る）。`after` も handle から作る。手で書く部分も同じ handle を返すので、`mamela import terraform` で取り込んだ物を、手で書いた宣言から参照できる。
- **種類ごとに effect を分ける理由:** manifest は種類ごとに操作（`Needs`、`Removes`、`Explicit`）を持ち、plan も種類ごとに出る。種類ごとの effect なら、型 → 種類 → 操作 → 要る権限（IAM のアクション、Proxmox の権限）と承認が一本でつながる。provider ごとにまとめると、Proxmox では「pool に VM を作る」と「名指しした本番の LXC を変える」が、AWS では IAM ロールとロググループが同じ型に隠れる。Emela には型の別名がないので、レシピの型は使う種類を並べて書く（生成した部分なら `use Kinds.AwsVpcs + Kinds.AwsSubnets`、Aws の Pome の手で書いた部分なら `use Aws.Vpcs + Aws.Subnets`）。長くなるが、それが「何を作るか」である。
- **手で書く部分:** site や境界を持つ provider は、それを受け取る範囲の関数を書く（`Proxmox.site(p, site, |px| ...)`）。中の VM は site の node・pool・VMID に作られる。ただし、これは宣言の中の約束である。本当に止めるのは provider の guard である。

### 4. ロールの Pome（K3s）

- K3s の種類（`NodeK3s`、`NodeK3sManifest`）は、Go の側では linux 拡張と同じ組み込みである。それでも Mamela の Pome は k3s を知らない（ADR 0006）。
- main は `nodes.Extend(node, ["NodeK3s", "NodeK3sManifest"])` で、そのノードの、その種類だけを宣言できる `use Mamela.Extension` を開き、`K3s.machine(ext, |k3s| ...)` に渡す。ほかの種類、`Machine` の種類、spec の `node` で別のノードを書くことは、どれも defect になる。種類は main が文字列で書く（Pome の定数 `K3s.KINDS` を使うと、Pome が自分に渡す種類を決めることになる）。
- server の宣言は `K3s.Cluster`（opaque）を返し、agent はそれを受け取る。agent を、main が渡していないクラスタに参加させることはできない（join token が渡るので）。
- K3s は effect を三つに分ける。
  - `Server`: server を動かす
  - `Agent`: agent を動かす
  - `Manifests`: cluster-admin で適用される manifest。クラスタの中では root と同じなので分ける
- k3s を起動するのは `Services` である（`Mamela.running(m, "k3s")`）。`Server`・`Agent` は入れるだけで起動しない（起動を宣言しなければ MAM-GRAPH-0202 の警告）。

### 5. capability が保証すること、しないこと

- **保証する:** レシピや Pome は、受け取った capability の操作でしか Graph に足せない。型に出ていない種類、受け取っていないノード、受け取っていない provider には足せない。コンパイルで止まる（E4401、E4403、E4301、E2105）か、defect になる（拡張に渡していない種類、`Machine` の種類、別のノード、別のノードの `Service`）。provider の名前の綴りの誤りと、provider に合わない種類は、`mamela eval` と `mamela check` が plan の前に断る（MAM-GRAPH-0111）。
- **「型」とは何か:**
  - 引数の型はソースに書く。
  - 関数が使う effect（`uses`）は推論され、`emela doc` や LSP には出るが、ソースには出ない。record のフィールドに capability を隠すこともできる。依存の Pome を読むときは `emela doc --format md` の `uses {...}` を見る。
  - pub なレシピに `-> () uses {}` と書くと、外の effect を使ったところで E4301 になる。ただし、自分で `SystemConsole` を開いて書くことと、入れ子の `Mamela.run` は `uses` に出ない（どちらも出力が 2 文書になり、Go が拒否する）。
- **保証しない:**
  - stdout に直接書くこと。`with SystemConsole { ... }` は R に何も残さない。ただし Go は stdout を厳密に 1 つの JSON 文書として読み、余計な出力があれば評価ごと拒否する（MAM-GRAPH-0009）ので、宣言を足すことはできず、失敗に倒れる。
  - 削除。宣言しなくなった物（`if` で外した物）のうち、この stack が作った VM などは消える（ADR 0013）。capability は足す力だけを表し、何が消えるかは plan で見る。
  - main が開いた範囲の中身。main は root を持つので、何でも開ける。
  - `Node` が何を指すか。`Node` は誰でも作れる値で、provider やロールの Pome は、宣言した物と違う `Node` を返せる。どのノードに何をするかは plan に出る（`on aduki` など）。宣言していないノードは Go が拒否する（MAM-GRAPH-0103）。
  - defect が評価を止めること。`Std.Exit.attempt` で defect を握りつぶすと、その宣言は足されずに評価が続く（足されないので安全側）。
- **権限を与えない:** capability は「この宣言の、この部分が、何を宣言できるか」の範囲である。何を自動で、何を承認で、何を拒否するかは、今までどおり Control Plane のホストの policy・承認・guard が決める（ADR 0011 の 7）。宣言から policy を広げる手段は作らない。
- **資格情報の権限:** 「AWS の IAM で足りるか」は capability では分からない。種類ごとの effect から、manifest の Needs を引けば分かる。照合は ADR 0011 の `grants` と `mamela check` が受け持つ（未実装）。

### 6. 書いた順と `with` の意味

- 文の順に意味はない。Mamela は依存で順を決める（`after`、ノードの種類どうしの決まった順。たとえばパッケージは APT のソースを、サービスはパッケージとファイルを待つ。MAM-PLAN-0151 など）。書く順を入れ替えても Graph の digest は変わらない。
- `with` は接続でもトランザクションでもない。capability の範囲を区切るだけである。
- 同じものを二度宣言すると、後勝ちではなく拒否される（MAM-GRAPH-0102、0110）。

### 7. Graph と Go の側

- Graph の JSON は変わらない。同じ宣言を古い書き方と新しい書き方で書くと、Graph の digest は一致する（移行の確かめ方）。
- `mamela import terraform` は、取り込んだ資源を宣言し、その handle の record を返す関数 `imported(p)` を書く。引数は main がその provider のために開いた `use Mamela.Provided` で、main は生成した `Kinds` を import しなくてよい。新しく足す資源から参照できる。生成したモジュールの名前が同じ二つの provider（`Aws.Kinds` と `Proxmox.Kinds`）は、Emela に import の別名がないので一つのファイルに書けない。`--provider` で provider ごとに別のファイルに書く。
- `mamela provider new` の雛形と README を新しい書き方にする。

### 8. Emela の制約

- 0.29.0 には、複数の effect を持つ capability を、より少ない effect の型で handler の init に渡すと、monomorphisation の内部エラーになるバグがある（`emela check` は通り、build で場所の出ない内部エラーになる）。関数の引数に渡して狭めるのは動く。Mamela の API は、handler の init には一つの effect の capability だけを渡す形にしている（`Provided`、`Extension`）。利用者は、レシピを handler でなく関数で書く。
- `use E` を式に書く形は 0.30 でエラーになる。新しい Pome は effect alias（`console <- Console`）で書く。
- 型の別名（`type X = use A + B`）は書けない（E1204）。
- JSON はまだ `x/json` で書く（`Std.Json` に移るのは別の変更）。

### 9. 版

Mamela Pome 0.5.0、K3s Pome 0.2.0、Proxmox Pome 0.3.0、Aws Pome 0.2.0。どれも `emela = "0.29.0"`。

- 公開する Pome は、公開済みの Mamela Pome に依存する（[docs/releasing.md](../releasing.md)）。順序は、Mamela 0.5.0 を公開 → K3s・Proxmox・Aws を公開、である。
- 宣言のリポジトリを新しい書き方にする前に、Control Plane の `mamela`（Emela 0.29.0 を固定したもの）と Pome のキャッシュを更新する。

## 代わりに考えたもの

- **provider ごとに一つの effect:** 型は短いが、上の 3 のとおり、権限の違う種類が同じ型に隠れる。manifest に種類の群（group）を足して、群ごとに effect を作る案もある。種類が多い provider で型が長すぎるなら、manifest の拡張として後で足せる。
- **宣言の中で権限を与える（`with Grant(...)`）:** AI が自分の変更を自動にできるので、採らない。
- **Graph の API を残し、capability の API を足す:** 古い API が残る間は、レシピの型が何も言わない書き方ができてしまう。破壊的に置き換える。
- **`Node` を opaque にする:** main は root を持ち、どのノードにも Machine を開けるので、main にとっては閉じ込めは強くならない。provider やロールの Pome が違う `Node` を返すことは防げるが、既にあるマシン（Mamela が作っていない）の `Node` を main が作る道が要る。今は plan に出るノードと MAM-GRAPH-0103 に任せ、残る課題にする。
- **Graph に「どの capability から来たか」を載せる:** digest が変わり、WASM の自己申告は信用できない。載せない。

## 残る課題

- `Node` を、宣言した物の handle からだけ作れる型にし、既にあるマシンは main だけが名指せるようにする（provider の Pome が違う `Node` を返せないように）。
- provider の境界（AWS の boundary）を、生成する範囲の関数の引数にする。manifest に「境界のフィールド」を書く拡張が要る。今は、一つの provider の中の名前は一つの空間なので、環境（stage・prod）は名前に前置して分ける。
- provider の manifest の Needs を、資源ごとの違いに合わせる（Proxmox の名指しした LXC の権限は `/vms/<vmid>` にある）。
- 自分自身を参照するセキュリティグループ、既存の資源を読むだけの参照（data source）、スタックをまたぐ参照、APT 以外のパッケージ管理。
- `emela doc` が module の説明と handler member を出さない（upstream に報告する）。
