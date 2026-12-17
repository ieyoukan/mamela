# Mamela — アーキテクチャ設計書

> Status: Draft / v0.3 / 2026-11-11（ADR 0006 で Proxmox を本体から外した）。設計の合意事項と未決事項を分けて記載する。
> Mamela は開発初期の構想であり、以下の API・DSL・CLI 例は実装済みを意味しない。
> Emela の記述は **Emela v0.27.0（2026-11-07）** の README / `spec/` に基づく。v0.29.0（2026-11-26）に上げたときに確かめ直したことは [emela-wasm.md](emela-wasm.md) の「Emela 0.29」。

## 1. 目的

Mamela は、[Emela](https://github.com/emela-lang/emela) で宣言したインフラの Desired State を、Go 製 Control Plane と Pull 型 Go Agent が継続的に収束させる IaC ツール。Kubernetes の Reconciliation モデルを、プロバイダーが作るマシン（Proxmox の VM、クラウドのインスタンスなど）、Linux パッケージ、systemd サービスに拡張する。Mamela 本体は特定の基盤を知らない。基盤ごとの知識はプロバイダー（Pome で配る WASM のプログラム）が持つ（ADR 0004、0006）。

最大の目標は **AI が生成した構成でも、制限された権限と決定的な安全ポリシーの下で自動適用できること**。コードの意味や実世界の副作用を完全に予測できるわけではないため、不明な変更は止める。

実装済みの例は [共通の Compute レシピ](../examples/portable) と [APT・systemd](design/emela-node-recipes.md) を参照。宣言からリソース・操作・権限への対応は `mamela caps --json` で確認できる。入力だけで決まる生成とホストの判断の分担は [ADR 0023](adr/0023-generate-in-emela-decide-in-go.md)、プロバイダーの選択、管理境界とアプリの権限を分ける案は [ADR 0024](adr/0024-portable-capabilities-and-boundaries.md) にまとめた。

### 設計目標

1. **決定論的 (Deterministic)**: 同じ入力からは、いつ・どこで実行しても同じ Resource Graph と同じ Plan が得られる。実世界の実行結果は決定的にできないので、決定性の境界（§3.1）を明示し、その外側は「再観測して判断する」。
2. **人間に優しい (Human-friendly)**: 何が・なぜ・どう変わるか（変わらないか）を、人が数秒で読めること。止めたときは理由と次の一手を必ず示す（§3.2）。
3. **安全 (Safe by default)**: 削除・置換・権限拡大は自動許可しない。安全性が不明なら停止。
4. **動作を IaC で保証する**: 検証環境そのものも宣言的に定義し、受け入れテストを実機の基盤の上で、guard を持つプロバイダーを通して再現可能に回す（[検証環境](lab.md)）。

### 原則

1. **Desired State first**: 宣言は命令列でなく目標状態を表す。
2. **Least authority**: Emela、Control Plane、Provider、Agent の権限を分ける。権限境界は Mamela のコードだけでなく、Proxmox の ACL など外部の仕組みでも二重に強制する。
3. **Continuous reconciliation**: 宣言と観測の差分を継続的に調整する。
4. **Observable & auditable**: 決定、変更、失敗、再試行の理由を追跡できる。Plan はその入力から再計算して検証できる。
5. **Explicit ownership**: 宣言から消えたリソースは、その宣言が作った物に限って、ホストでの承認のあとに削除する（ADR 0013）。ほかの物は削除しない。Mamela が作っていないリソースを取り込まない。
6. **Idempotent operations**: 再起動・ネットワーク断・重複配送でも収束可能にする。

## 2. スコープ

MVP: プロバイダー（Proxmox VE など）を通した Ubuntu のマシンの作成/観測、cloud-init による Agent 配備、Agent の Pull、APT の状態観測と承認済みインストール、systemd サービスの有効化/稼働、差分/承認/履歴、SQLite を用いた単一 Control Plane。Emela → WASM の構成評価経路は最初に PoC を行う。

MVP 対象外: 任意コマンド/任意スクリプト、マシン/Volume の自動削除、未知の APT ソースの自動追加、無条件アップグレード（承認なしの、または何が上がるか分からない `apt-get upgrade`。linux 拡張の `NodeAptUpgrades` は、宣言した origin からの保留中の更新を、plan が全行と digest で示した変更集合のとおりに、承認のたびに上げるもので、これには当たらない。§6「APT の計画」）、既存（Mamela 管理外）のマシンの取り込み（プロバイダーが「Mamela が別の形で作ったもの」と認めたものの引き継ぎ `adopt` だけは、明示操作で行える）、マルチクラウド、HA Control Plane、無停止や完全ロールバックの保証。

## 3. 全体構成

~~~text
AI / Human / Git
      |
   *.emel + Pome.toml + Pome.lock
      |
 emela build --target wasm   (固定バージョン / ネットワークなし / lock 必須)
      |
 main.wasm  ── Go: import allowlist 検査 (wasi:cli の stdout / stderr / exit / types のみ)
      |
 wasmtime run -S p3=y   (固定バージョン / FS・ネットワーク・env なし / 時間・メモリ・出力量制限)
      |  stdout: mamela-graph/v1 (JSON 1 文書)
      v
+-----------------------------------------------------------+
| Go Control Plane                                          |
| Parse + Canonicalize + Schema + Ownership + Plan + Policy |
| SQLite: resources, revisions, observations, operations    |
| Provider host (WASM, permit, guard) + reconciler          |
| Agent config/signing + event log                          |
+----------------------+------------------------------------+
          |           ^
   基盤の API          |  HTTPS Pull / report (mTLS)
   (境界を限った Token) |
          |            |
   Ubuntu マシン   Go Agent (per machine)
     cloud-init   APT / systemd / local observation & policy
~~~

**信頼境界:** Emela/WASM は構成グラフを stdout に書くだけで、クラウド API・ネットワーク・ホストファイルにはアクセスできない。これは Emela の型/Effect 検査ではなく、**WASM コンポーネントの import 集合**で構造的に保証する（§9）。Go 側は生成物も信頼せず、型付きスキーマ、権限、計画と状態を検証する。基盤の API への操作は Control Plane が実行する（隔離したプロバイダーが頼む要求を、host が承認した許可の範囲だけ送る）。OS 操作はマシン内の Go Agent が実行する。

### 3.1 決定性の境界

| 段階 | 入力 | 決定的か | 担保の方法 |
|---|---|---|---|
| 評価 (Emela → Graph) | ソースツリー hash、`Pome.lock`、emela / wasmtime のバージョン | **決定的** | env / random / clock の import を禁止。引数・stdin を与えない。正規化後の digest で比較 |
| 検証・正規化 | Graph テキスト、Schema バージョン | **決定的** | 純粋関数。キー順・単位・既定値を正規化してから digest |
| 計画 (Plan) | Desired Revision digest、Observation Snapshot、Policy バージョン | **決定的** | 壁時計を読まない。時刻は Snapshot の `asOf` としてだけ入る。出力順は安定ソート。Plan digest は全入力を含む |
| 実行 | Plan + 実世界 | **非決定的** | Operation ID を Plan digest + 手順番号から導出し冪等キーにする。結果が不明なら再観測 |
| Agent のローカル判断 | 署名済み Revision、ローカル観測、組込み禁止ルール | **決定的** | 同じ Revision と観測から同じ操作列を出す |

- 計画の入力は SQLite に保存し、`mamela plan --replay <plan-id>` で再計算して digest 一致を確認できるようにする（監査と回帰テストのため）。
- ツールチェーン（Go、emela、wasmtime）とマシンのイメージは、バージョンと digest を固定する。暗黙の「latest」を使わない。
- CI では同じソースを 2 回評価して Graph digest の一致を確認する。

### 3.2 人間に優しい UX

- **Plan は Terraform 風の差分 + 判定 + 理由**で表示する。各変更に `Auto` / `ApprovalRequired` / `Denied` と、安定した理由コード（例: `MAM-POL-0102`）、平易な一文、解消方法を付ける。
- **何もしないことも明示する**: 「宣言から消えたが別の宣言が作ったため保持」「観測が古いため保留」など、実行しない理由も表示する。
- `mamela plan` / `diff` / `describe` は常に読み取り専用で、いつ実行しても安全。変更は `mamela apply <plan-id>` だけが行い、Plan digest が一致しなければ拒否する。
- 人が書く値は人の単位で書ける（`memory: 8 GiB`）。内部では正規化する。
- 名前は人が付けたものを主に表示し、UID は短縮して併記する。
- エラーは「何が」「どこで（宣言のリソース名/フィールド）」「なぜ」「どうすればよいか」の順で表示する。`mamela explain <理由コード>` で詳細を出す。
- 既定値は安全側に寄せ、必須フィールドを最小にする。

### 技術選定

| 領域 | 採用/方針 |
|---|---|
| DSL | Emela v0.29 系（`.emel`、Pome）。バージョン固定 |
| DSL 実行 | WASM（WASI 0.3 component）+ Wasmtime CLI（49 以上、固定バージョン）の隔離子プロセス |
| Emela → Go の受け渡し | stdout に JSON 1 文書 `mamela-graph/v1`（Emela 側は `x/json`（v0.3.1）、Go 側は `encoding/json/v2`。§9.2） |
| Control Plane / CLI | Go |
| 状態ストア | SQLite（WAL、単一 writer を想定） |
| マシンの Provider | Pome で配る外部の WASM プロバイダー（Proxmox は [mamela-proxmox](https://github.com/ieyoukan/mamela-proxmox)、AWS 風の API は `examples/ec2`）。API Token は境界を限ったもの。安全装置（guard、明示操作、スクリプト）もプロバイダーが書く |
| 初期設定 | cloud-init。Agent の導入は Mamela が作る seed（NoCloud の ISO、EC2 では user-data。§10） |
| マシン内の変更 | Pull 型 Go Agent、APT、systemd |
| ノード認証 | 初回限定トークン → mTLS 証明書 |
| Agent ローカル永続化 | SQLite または原子的なローカルキャッシュ（検証時に確定） |

### 実行形態

初期リリースは **単一プロセス/単一アクティブ Control Plane + SQLite**。API と Reconciler は同一バイナリに統合可能。SQLite を複数の独立ノードで共有しない。HA と分散ロックが必要になった場合は、ストレージとリーダー選出を別途再設計する（初期段階から PostgreSQL 移行を前提にはしない）。

[単体で動く Control Plane](standalone.md) に必要な機能だけを追加できる（[ADR 0025](adr/0025-execution-and-standalone-control-plane.md)）。ノード側で常駐させる場合は pull、必要時だけ呼び出す場合は SSH または Local を使う。GitOps を使う場合だけ独立したクライアントを導入する。

CP 自身を別の CP が管理する形（platform stack）と、基盤の資格情報を効果の区分ごとに分けて一回の apply だけ発行する案は [ADR 0026](adr/0026-managing-control-plane-and-ephemeral-runners.md)（提案）にまとめた。管理する CP は権限を作らず、運用者が固定したロールを引き受けて、承認した plan に要る分だけに絞る。

プログラムは三つに分ける（ADR 0012）。mamelet はマシンのエージェント、mamela は宣言・plan・承認・apply・明示操作・取り込み（Control Plane のホストでは `mamela serve` と、mamelacd 向けの局所 API `mamela api`）、mamelacd は Git の宣言に揃え続ける。mamelacd は GitHub のトークンと自分の DB だけを持ち、plan・承認・apply は `mamela api` に頼む。

## 4. リソースモデル

### Emela の宣言

宣言は、資源を capability（Emela の `use E`）を通してだけ足す（Mamela Pome 0.5.0 から。[ADR 0017](adr/0017-capabilities-in-declarations.md)、[ADR 0018](adr/0018-trusted-pomes.md)）。

**基本の形:** 小さな宣言は、すべてを `main` に書く。型は推論されるので、何も書き足さなくてよい。次は、例の EC2 プロバイダーのインスタンス 1 台に nginx を入れて動かす宣言である（`examples/homelab` と同じ Graph になる）。別のプロバイダー（Proxmox なら `github.com/ieyoukan/mamela-proxmox/pome`）を使うときは、マシンの宣言だけが変わる。

~~~emela
import Mamela
import Ec2.{Instance}

fn main() {
  Mamela.run(|nodes, providers| {
    Ec2.provider(providers, |ec2| {
      app = ec2.launch(
        Instance(
          name: "app-server",
          image_id: "ami-0123456789abcdef0",
          instance_type: "t3.small",
          subnet_id: "subnet-0123456789abcdef0",
          security_group_id: "sg-0123456789abcdef0",
          root_device: "/dev/sda1",
          disk_gib: 10,
        ),
      )
      with m = nodes.Machine(app) {
        m.package("nginx")
        Mamela.running(m, "nginx")
      }
    })
  })
}
~~~

- `Mamela.run` は本体に 2 つの root の capability（`nodes: use Mamela.AnyNode`、`providers: use Mamela.AnyProvider`）を渡し、本体が終わると Graph を 1 文書として stdout に書く。stdout へは `Mamela.run` が自分で書くので、宣言は `SystemConsole` を開かない。
- root は自分では何も宣言しない。範囲の狭い capability を開くだけである。
  - `with m = nodes.Machine(node) { ... }`: そのノードだけに、組み込みの種類ごとの effect（`Mamela.Packages`、`Services`、`Files`、`Artifacts`、`Users`、`AptRepos`、`AptUpgrades`、`Mamelet`）。
  - provider の Pome の範囲の関数（`Ec2.provider(providers, |ec2| ...)`、生成した `Kv.provider(providers, |kv| ...)`、`Proxmox.site(providers, site(), |px| ...)`）: Pome が自分の名前で provider を開き、その provider の資源だけを宣言する。`main` は provider の名前を書かない。
  - ロールの Pome（K3s 0.2.x の `K3s.machine(nodes, node, |k3s| ...)`）: そのノードの、その Pome の種類（`NodeK3s`、`NodeK3sManifest`）だけ。K3s 0.3.0 からは root を受け取らず、`main` が `nodes.Nodes` で渡した範囲だけ（下）。
- **root を受け取る Pome は信用したものだけ:** root を受け取る Pome は何でも宣言できる。effect の意味を決める Mamela の Pome 自身もそうである。運用者は、そういう Pome を `mamela.providers.toml` の `[trusted_pomes]` に、`Pome.lock` の hash で固定する（下の「2段階のポリシー」）。
- **信用しない Pome には root を渡さない:** `main` が `with p = providers.Provider("name") { ... }`（その provider の資源だけ、`use Mamela.Provided`）、`with k3s = nodes.Nodes([s1, s2, w1], ["NodeK3sExisting"]) { ... }`（`main` が書いたノードの、書いた種類だけ、`use Mamela.SomeNodes`。Mamela Pome 0.6.0、ADR 0022）や `with ext = nodes.Extend(node, kinds) { ... }`（そのノードの、`main` が名指した種類だけ、`use Mamela.Extension`）で絞ってから渡す（ADR 0017 の 2 段の形。K3s なら `K3s.machine_on(ext, ...)`）。`nodes.Nodes` で渡した範囲は Graph の `grants` に記録され、Go がもう一度確かめる（MAM-GRAPH-0112）。root の名前を持たない Pome（K3s 0.3.0 から）は信用しなくてよい。`main` で provider の資源を直接宣言するときも、この形で `p.provided(...)` を呼ぶ。ただし、Control Plane の検査は Pome の src の名前を見るので、root を受け取る関数も持つ Pome（生成した Pome、K3s 0.2.0）は、2 段の形で使っても、信用していなければ警告（`strict_pins` では拒否）になる。

**レシピ:** 使い回すとき、他人にコードを渡すときは、宣言の一部を関数（レシピ）に分け、要る effect だけを引数の型に書く。次はリポジトリにある例（`examples/homelab/src/main.emel`）で、上の宣言の nginx の部分をレシピ `web` にしたものである。

~~~emela
import Mamela
import Ec2.{Instance}

fn main() {
  Mamela.run(|nodes, providers| {
    Ec2.provider(providers, |ec2| {
      app = ec2.launch(
        Instance(
          name: "app-server",
          image_id: "ami-0123456789abcdef0",
          instance_type: "t3.small",
          subnet_id: "subnet-0123456789abcdef0",
          security_group_id: "sg-0123456789abcdef0",
          root_device: "/dev/sda1",
          disk_gib: 10,
        ),
      )
      with server = nodes.Machine(app) {
        web(server)
      }
    })
  })
}

## nginx installed and running: a recipe that may declare packages and services, on the machine it
## is given, and nothing else.
fn web(m: use Mamela.Packages + Mamela.Services) {
  m.package("nginx")
  Mamela.running(m, "nginx")
}
~~~

- レシピが型を越えて宣言しようとすると、コンパイルで止まる（E4401、E4403、E4301。評価では MAM-EVAL-0101）。
- 型が言うのは「何の種類を宣言できるか」であり、「安全か」ではない。何を自動で、何を承認で行い、何を拒否するかは、これまでどおり Control Plane の policy・承認・guard が決める。宣言から外した物（消える物）は、型ではなく plan に出る。

この記述は目標状態の定義であり、評価時に `apt install` や基盤の API を実行しない。Emela の WASM 出力からはそもそも実行できない（§9）。文の順に意味はなく、Mamela が依存で順を決める（書く順を入れ替えても Graph の digest は変わらない）。`with` は接続でもトランザクションでもなく、capability の範囲を区切るだけである。

### 中間表現（説明用 YAML）

~~~yaml
apiVersion: mamela.dev/v1alpha1
kind: ProxmoxVM            # プロバイダーの node kind（例）
metadata:
  uid: vm-01
  name: app-server
  generation: 3
  resourceVersion: "105"
spec:
  provider: proxmox
  image: ubuntu-24.04
  cpu: 4
  memoryMiB: 8192
  deletionPolicy: Retain
status:
  observedGeneration: 3
  phase: Ready
  externalID: "pve/<node>/<vmid>"
  conditions:
    - type: Ready
      status: "True"
---
apiVersion: mamela.dev/v1alpha1
kind: NodePackage
metadata:
  name: app-server/nginx
spec:
  nodeRef: app-server
  name: nginx
  state: Present
  removalPolicy: Deny
---
apiVersion: mamela.dev/v1alpha1
kind: NodeService
metadata:
  name: app-server/nginx-service
spec:
  nodeRef: app-server
  name: nginx
  enabled: true
  running: true
  dependsOn:
    - app-server/nginx
~~~

識別子は `kind + scope + stable UID` を基本とする。名前の再利用で別のマシンを誤操作しない。型固有の Schema と参照解決は Go 側で行う。

- `metadata.generation`: Spec の更新世代。
- `metadata.resourceVersion`: 楽観的な競合検出用。
- `status.observedGeneration`: Controller が処理を試みた世代。成功を意味しない。
- `conditions`: Ready / Reconciling / Blocked / Degraded と理由コード。
- `externalID`: 基盤の実リソース（Proxmox の VMID、EC2 のインスタンス ID など）との対応。必ず再観測して確認。
- 定義から消したときの実体: その宣言が作った物は削除する。policy の `removal = "retain"` で全体を残せる（ADR 0013）。

### 所有の目印

Mamela が管理するのは、次の **両方** を満たすものだけである（ADR 0004）。一つでも欠けたら `Foreign` として扱い、観測だけ行い変更しない。

- プロバイダーが、自分の印（タグ、マーカーなど）がすべてそろっていると申告する（`owned`）。
- Mamela が、作る前に記録した ID（作成の記録）と一致する。印だけでは足りない。

印の中身はプロバイダーが決める。Proxmox では、Mamela 専用 pool、VMID の予約範囲、タグ、説明欄の所有マーカーである（mamela-proxmox）。以前に別の形で Mamela が作ったもの（旧組み込みプロバイダーの VM）は、プロバイダーが `adoptable` と申告し、人が引き継ぎの明示操作（`mamela act`）を確かめたときだけ Mamela のものになる。

- **引き継ぐ対象になるもの:** Terraform から取り込んだ物（ADR 0009）と、宣言が IDs（VMID など）で名指しした物（プロバイダーの種類が `kit.Adopter` を持つとき）も、`adoptable` になる。Mamela の印を持つ物は、名指ししても引き継がない。
- **プレビュー:** 引き継ぐまで、plan は何も変えない（MAM-PLAN-0114）。プロバイダーは、引き継いだあとに要る変更をプレビュー（`DiffResult.Previews`）として返す。plan はその理由を差分（`update-vm (once adopted): ...`）として示し、引き継げば何が変わるかを注記に書く。プレビューは、変更と同じく host が確かめる（宣言したリソースか、観測した物を指すか、観測した版に基づくか）。引き継ぐ対象のものでなければ拒む。plan の変更にはならず、承認も送信もされない。apply は観測し直すが、プレビューは見ない。
- **引き継いだ物:** 引き継いだ物は、作成の記録を持つ（`plan_digest` が `act:` で始まる）。Mamela の物として変えられるが、宣言から消しても削除しない（MAM-PLAN-0308）。

## 5. Control Plane と SQLite

**3種類の状態を区別する。**

| データ | 意味 | 正本 |
|---|---|---|
| Desired State | 管理したい構成 | SQLite の有効 Revision |
| Observed State | 最後に見えた実状態（時刻付き） | 観測結果のキャッシュ。実機が最終情報源 |
| Execution State | 操作、事前条件、リトライ、結果 | SQLite の操作ジャーナル |

SQLite の WAL モードとトランザクションを使い、**単一 Control Plane** の変更を整合させる。DB は API サーバーのローカル永続ディスク上に置き、バックアップ/復元（`mamela backup`・`mamela restore`、[recovery.md](recovery.md)）、マイグレーションを運用要件とする。別プロセス/複数ノードからの共有ファイル直接書き込みや NFS 上の WAL 前提運用はしない。

### 概念テーブル

- `resources`: UID / kind / owner / desired spec / generation / resourceVersion / lifecycle。
- `observations`: observed spec/status / observedGeneration / observedAt / condition。
- `revisions`: canonical graph / source tree hash / lock hash / toolchain versions / revision digest / approvals / activation。
- `plans`: inputs (revision digest, snapshot id, policy version) / changes / preconditions / decisions / digest。
- `approvals`: plan digest / approver / scope / validity / consumedAt。
- `operations`: operation ID / resource ID / intent / stage / lease / retry / external request/task ID。
- `agents`: node identity / certificate serial / revision / heartbeat。
- `events`: durable append-oriented event log。

可変リソース構造は JSON 列に格納し、UID、Generation、Operation ID 等は独立した列・制約にする。JSON 列は Go 側で正規化（キー順固定）してから書く。型検証は Go の Schema レイヤで行う。

### 同時実行・障害復旧

- `resourceVersion` / Generation を用いて競合更新を拒否する。
- リソース/ノードごとに操作を直列化し、実行前に DB に Intent を書く。
- **apply は 1 つの DB につき 1 つだけ**動く。DB の隣の `<db>.apply.lock` を OS のファイルロック（flock）で取り、CLI の `mamela apply` と `mamela api` の apply が同時に走らない（走らせようとした側は MAM-REC-0009 で止まる）。plan ごと・リソースごとの lease にしなかったのは、apply が最初に観測した世界を前提にするためで、リソース単位の排他では「先の apply が作る前に観測した 2 つめが、同じ create をもう一度送る」を防げない。ロックは持ち主のプロセスが終われば（`kill -9` でも）OS が手放すので、落ちた apply が次を止めない。この排他は plan・承認・`mamela act` には掛からない。
- SQLite のトランザクションはすべて `BEGIN IMMEDIATE` で始め（書く前に読むトランザクションが、別の接続の commit のあとに待たずに `database is locked` で落ちるのを避ける）、起動時の migration は、書き込みロックの中でスキーマの版を読み直す。複数のプログラム（`mamela serve`、`mamela api`、CLI）が同時に起動しても、migration は 1 度だけ行われる。
- **migration の前に退避する。** 中身のある DB は、変更の前に `<db>.pre-migrate-<旧版>` へ丸ごと写す（VACUUM INTO。権限 0600）。migration は全部が通るか、何も変わらないかである。新しい版の Mamela が上げた DB を古い Mamela が開くと、MAM-DB-0001 で断り、どの Mamela が上げたかと、戻すための退避ファイルを示す。
- **保持:** 承認されず、操作の記録もない plan は、30 日たつと消える（その plan だけが使っていた revision・観測・policy・プロバイダーのプログラムと、その plan の event も）。plan が使わない 30 日より古い観測（apply が最初に保存したもの）も消える。承認された plan、operation を持つ plan、plan に属さない event は残す（何を許し、何をしたかの記録）。`mamela plan` が 1 時間に 1 回、片付ける。DB のファイルは縮まない（空いた場所を再利用する）。
- 外部 API と DB を一つのトランザクションにできない。Exactly-once を仮定しない。
- プロバイダーの作成は、作る前に決まる ID（Proxmox の VMID、EC2 のクライアントトークン）を Intent（作成の記録）に先に書いてから送る。同じ ID での再作成は API 側で失敗するか同じものを返すため、二重作成の自然な防止になる。再起動後は、その ID と所有の印で再観測する。
- Lease は期限付き。失効後の引継ぎ時も再観測と fencing 相当の仕組みを用いる。落ちた apply の claim は、lease（3 時間）を待たず、次の apply が手放す。持ち主（worker）の名前は `<host>/<pid>#<開始時刻>` で、開始時刻は Linux では boot id と `/proc/<pid>/stat` の starttime である。pid だけで見ると、再起動した service が同じ pid をもらったときや、再起動後に別のプロセスが同じ pid を使うときに、死んだ worker の claim が生きているものと見なされて残る。pid が生きていても開始時刻が違えば、別のプロセスなので claim を手放す（開始時刻が分からない環境と、古い版が書いた `host/pid` は、pid が生きている限り生きているものと見る）。手放した操作は結果が不明として扱い、次の apply は観測してから動く。
- **`mamela api` は止められても、動いている apply を途中で切らない。** SIGTERM を受けると、新しい要求を受けつけず（順番待ちの要求は 503 で断る）、動いている要求（apply）が終わるまで待つ（`--drain-timeout`、既定 10 分）。それを超えたら要求を取り消し、その worker の終わっていない claim を「結果不明」に直してから終わる（次の apply は観測してから動く）。systemd の `TimeoutStopSec` は、これより長くする（`mamela controlplane` が書く unit は 660 秒。すでに入れた unit には自分で足す）。
- **`mamela api` は、本体が届き切るまでロックを取らない。** 要求の本体は、最大サイズ（JSON は 1 MiB、tree は 64 MiB）と読み込みの期限（60 秒）の中で読み切ってから、plan・承認・apply の順番待ちに入る。ソケットを開けて本体を送り切らない者がいても、ほかの要求は止まらない。
- Status と Event は、実行結果が不明なときに「成功」を推測しない。

## 6. Reconciliation

1. ソース変更を受け付け、`emela check` で型検査・Effect 検査する。
2. ネットワークなしで `emela build --target wasm` し、`main.wasm` の import を allowlist 検査する。
3. WASM を隔離評価し、`mamela-graph/v1` を読み取って正規化した Resource Graph を作る。
4. Go が Schema、所有権、参照、依存関係、Policy を検証し、immutable Revision とする。
5. Desired と Observation Snapshot の差から Plan を作り、観測の鮮度と前提条件を付ける。
6. 各変更を `Auto` / `ApprovalRequired` / `Denied` に分類し、理由コードを付ける。
7. 許可された操作だけを Plan digest に紐づける。
8. Provider / Agent が実行前に事前条件を再評価し、実行する。
9. 結果・Conditions・Events を書き戻す。ドリフト時は新しい Snapshot で再計画する。

マシン Ready → Agent enrolled/healthy → NodePackage Ready → NodeService Ready の依存グラフで進める。Agent が未登録でもマシンを作り直さない。マシンの起動のような `late` の変更は、その実行のほかのすべての変更（作成）の後に行う。APT 操作はノードごとに直列化する。失敗時は指数 Backoff と回数制限を使う。jitter は乱数でなく、Operation ID から導いた値にして再現可能にする。

### 健康（health、ADR 0020）

plan とは別に、資源ごとの健康（`ok`・`degraded`・`unhealthy`・`unknown`、理由コード `MAM-HEALTH-*`）を、同じ観測から決定的に計算する（`internal/health`、`plan.Health`）。出どころは三つで、本体は基盤を知らないまま（ADR 0006）である。プロバイダーが観測で返す `health`（省略でき、返さなければ `unknown`）、ノード拡張が mamelet の報告から言うもの（`Planner.Health`。既存の k3s の Ready・etcd・版上げの失敗）、本体の規則（mamelet が報告しない・古い・revision を拒む、`running` と宣言したサービスが動いていない、guard の warn・block）。健康は plan・snapshot・その digest に入らず、承認・停止・apply の判断に使わない。`mamela health`、局所 API の `/v1/health`、mamelacd の commit status `mamela/health: <dir>`・ログ・任意の webhook で見る。理由はアドレス・ホスト名・秘密を伏せる（`health.Redact`）。

### Pull 型 Agent

- Agent は自ノード宛ての構成のみ HTTPS で Pull する。
- 普段は定期 Pull（初期案 30–60 秒 + ノード ID 由来の固定オフセット）。Long Poll は後から追加可能。
- Revision にノード ID、digest、有効期限、許可操作を含め、署名を検証する。
- Agent は実状態を観測し、ローカル Policy と前提条件を確認してから操作する。
- 結果・観測・heartbeat を Control Plane に返す。
- オフライン時は新規の高リスク処理を行わない。キャッシュを使った修復は有効期限と許可済み操作範囲に限定する。
- Policy を Agent に送る場合も、Agent 自体に変更不能な禁止操作を持たせる。ネットワークからの命令だけで制限を緩和できないようにする。

### APT の計画

[apt の Pome](../pome/apt/src/lib.emel) はパッケージ群、配布元と署名鍵、更新対象の origin を Emela で組み立て、既存の `NodePackage`、`NodeAptRepo`、`NodeAptUpgrades` を宣言する。配布元ファイルの書式も Emela で定義し、Control Plane と mamelet が同じひな形を組み込む。[Emela と Go の分担](design/emela-node-recipes.md) に、ひな形の更新手順とほかの機能への適用範囲を記す。

パッケージ名だけでは実際の変更を決められない（依存・Recommends・削除が起き得る）。

1. Agent が `apt-get -s`（シミュレーション）で実際の変更集合（導入/更新/削除されるパッケージとバージョン）を計算して報告する。
2. Control Plane はその集合を Plan に含め、判定と承認をその集合に紐づける。
3. Agent は実行直前に再シミュレーションし、集合が承認時と異なれば実行せず再計画を要求する。
4. 削除を含む集合は `Denied`。

入っているパッケージの更新（linux 拡張の `NodeAptUpgrades`、ADR 0016 §9）も同じ形である。宣言は「どの origin（Debian のセキュリティ・アーカイブなど）からの更新を上げるか」だけを言い、Agent が、候補の版がその origin から来るパッケージを `apt-get -s dist-upgrade` で見つけ、その版に固定した `apt-get -s install --only-upgrade <package>=<version> ...` の変更集合を報告する。plan はすべての行（前と後の版と origin）と digest を示し、承認はその digest に結び付く。Agent は直前に再シミュレーションし、同じ集合のときだけ上げる。何が上がるかを承認する人が見て決めるので、「無条件アップグレード」（§2 の MVP 対象外）ではない。Agent が承認なしに行うのは、一覧が 12 時間より古いときの `apt-get update`（apt-daily と同じ。入っているものは変えない）だけで、Mamela が変えないノード（observe-only、Control Plane のホスト）では行わない。

## 7. セキュリティ / AI 自動適用

### 2段階のポリシー

**構成評価の安全性:** WASM コンポーネントの import を `wasi:cli` の stdout / stderr / exit / types に限定し、Wasmtime にはディレクトリ・ネットワーク・環境変数を渡さない。CPU 時間、メモリ、出力量も制限する。Emela の型と Effect は、構成を書く人への補助と、Mamela 用 Pome 内の能力分離に使う（宣言の capability。レシピや provider・ロールの Pome は、受け取った capability の範囲でしか宣言できない。ADR 0017）。コンパイル成功はインフラ変更の安全性を意味しない。

**信用する Pome（ADR 0018）:** capability の意味を決めるのは Mamela の Pome で、root の capability（`AnyNode`、`AnyProvider`）を受け取る Pome は何でも宣言できる。どちらも宣言のツリー（`Pome.toml`、`[replace]`、`Pome.lock`）が選ぶので、運用者が `mamela.providers.toml` の `[trusted_pomes]` に、Pome のソースのパスと `Pome.lock` の hash（`h1:...`。`emela pome verify` がキャッシュをこれと照合する）で固定する。`mamela provider pin <宣言のディレクトリ>` がその行を出す。plan は、評価のすぐ後、provider を起動する前に、宣言の依存を確かめる。

| 状況 | 結果 |
|---|---|
| 固定した Pome が `[replace]` のディレクトリから来る、または `Pome.lock` の hash が固定と違う | 拒否（MAM-PRV-0013） |
| src（コメントの外）に root の名前を持つ Pome が、固定されていない（Mamela の Pome 自身も対象） | 警告。`strict_pins = true` なら拒否（MAM-PRV-0014） |
| root を受け取らない Pome | 何もしない（受け取った狭い capability しか使えない） |

- 見るのは src の名前だけで、型は推論しない。固定する前に、人が Pome の src を読む。Pome に root を渡すのは `main` で、その呼び出しは PR に出る。
- `mamela eval` と `mamela check` は運用者の設定を読まないので、この検査をしない。
- 開発中の `[replace]` は信用できない。examples は警告つきで plan できるが、`strict_pins` では拒否される。

**実操作の安全性:** Go Policy Engine が操作種別、変更量、所有権、承認、実状態を評価し、Agent/Provider が実行直前にも検証する。生成されたコードや Plan 自体を権限の正本としない。

| 判定 | 例 | デフォルト |
|---|---|---|
| Auto | 読み取り、明示許可されたサービス再起動 | 事前条件を満たした場合のみ |
| ApprovalRequired | 初回パッケージ追加、プロバイダーの変更（マシンの作成・大きさの変更など）、サービス停止、Firewall 拡大 | 承認待ち |
| Denied | plan の中の削除・データを失う変更、破壊的置換、任意 shell 実行、未知の APT source、`Foreign` リソースへの変更、Control Plane のホストの変更、観測だけ（observe-only）の名前の変更 | 拒否 |

APT インストールは maintainer script の特権実行を含み得るため「追加だから安全」としない。許可済み apt source / package/version、signature verification、変更集合の検証と承認が必要。サービスを起動するだけでも副作用はあり得る。

### 観測だけ（observe-only）

すでにある物（手で作ったマシンなど）を Mamela の下に置くとき、最初は何も危険にさらさない。Mamela は観測し、宣言との差を plan に示し、何も変えない。変えてよくなったら、人が Control Plane のホストで外す。

- **書く場所:** policy の `observeOnly`（名前のリスト）か、site（`mamela.site.toml`）の最上位の `observe_only`。どちらも、マシン（ノード）の名前か、プロバイダーのリソースの名前である。名前の形は、宣言の名前と同じ規則で確かめる。site の分は、Control Plane のホストを保護するのと同じく、いまの policy に足される（`currentPolicy`）。
- **plan:** その名前の変更と、その名前のマシンの上の変更（パッケージ、サービス、mamelet の更新、k3s、linux 拡張の資源）は、差を示したうえで拒否する（MAM-POL-0312）。表示は `[DENIED: observe-only]` で、まとめの行は `3 denied (2 observe-only)` のように数を分けて言う。
  - 作成も同じである。その名前の物がまだなければ、作成を示して拒否する。
  - 削除（ADR 0013）は plan に載せない。残す理由（MAM-POL-0312）を示す。
  - ほかの理由で拒否される操作（Foreign の変更 MAM-POL-0303 など）は、その理由のまま示す。外しても通らないからである。
  - Control Plane のホストでもある名前は、MAM-POL-0308 が先である。
- **ノード:** observe-only のノードの revision には、許可を何も入れない（パッケージの導入、サービスの一度きりの操作と自動起動の repair、mamelet の更新、拡張の許可）。plan のたびに、前からある許可も外す。mamelet は、それまでどおり観測して報告する。
- **明示操作:** `mamela act` は、observe-only の名前に、引き継ぎ（`adopts`）の操作だけを行う。引き継ぎは、プロバイダーの契約で Mamela の印を付けるだけで、observe-only のまま Mamela の物にする方法である。ほかの操作は MAM-POL-0312 で断る。`act` は `--policy` で policy のファイルを読む（site の `observe_only` は、いつも読む）。Control Plane のホストには、引き継ぎも行わない（MAM-POL-0308）。
- **外す:** plan が期待どおりの差を示したら、policy のファイルか site から名前を外し、plan し直す。policy の digest が変わるので、外す前に作った plan は apply されない（MAM-REC-0010）。足すときも同じである。
- **gitops:** mamelacd は、observe-only で止めた変更を、失敗としても、承認するものとしても扱わない。commit の状態は success で「held by observe-only」と言い、PR のコメントは外し方を言う。ほかの変更がなければ、poll のたびには plan し直さない（ブランチの先頭は resync の間隔ごと。[gitops.md](gitops.md)）。

すでにある物を名指しで引き継ぐ流れは、次のとおりである。

1. 名前を `observe_only` に入れる。
2. 宣言が、その物を IDs（VMID など）で名指しする（プロバイダーの種類が `kit.Adopter` を持つとき）。
3. plan は、その物を「引き継ぐ対象」として待たせ（MAM-PLAN-0114）、引き継いだら何が変わるかを示す（プロバイダーのプレビュー）。何も承認できない。
4. 人が `mamela act --confirm <name> <adopt-op> "<ID>" <pome-dir>` で引き継ぐ。印が付くだけである。
5. plan は、宣言との差を、observe-only の拒否として示す。期待どおりなら、名前を外す。

### 削除と承認

- 未宣言 → その宣言が作った物で、種類に削除する操作があれば、plan に削除として現れる（要承認。ADR 0013）。それ以外は `Unmanaged/Orphaned` として保持し、理由を示す。Mamela が引き継いだ物（MAM-PLAN-0308）と、観測だけの名前の物（MAM-POL-0312）は、削除しない。再起動・引き継ぎは、プロバイダーが明示操作として宣言したものだけを、`mamela act` で人が名前を打ち直したときに行う（§7.1）。
- 承認は Plan digest、対象 ID、操作範囲、期限に結びつけ、変更で失効する。
- **一度きりの許可（grant）には寿命がある。** apply が許可を revision に入れるとき、期限も記録する（結果を待つ時間に 15 分を足したもの。承認の期限が先ならそちら）。Control Plane は、期限を過ぎた許可と、期限のない許可（0.3.1 以前の Control Plane が入れたもの）を、revision から外して配る。revision 自体の有効期間は取得のたびに付け直されるので、許可の寿命にはならない。期限は DB の revision にだけ持ち、署名する内容（wire）には入れない（旧い mamelet は知らないメンバーを丸ごと断る）。承認が切れたあとは、承認が要る操作の許可を出さない（MAM-NODE-0120）。agent が不在で apply が「結果不明」で止まっても、許可が後から（承認の期限後や、宣言から消したあとに）実行されることはない。
- **宣言から消えた物には許可を残さない。外すのは、承認した plan を apply するときだけである。** plan は、候補の宣言（承認前の PR やブランチ）でも作るので、plan が既存の項目・許可を外したり変えたりしてはならない（`node.Publish` は観測の対象を足すだけ）。承認済みの plan を apply するとき、Reconciler が、plan の確認（providers の一致、承認）のあと、最初の操作の前に `node.Prune` を一度呼ぶ。`Prune` は、その plan の宣言にない package・service・manifest・k3s・mamelet の項目を、許可（一度きりの許可、自動起動の repair、manifest の書き込み）ごと revision から外す。外すのは許可と観測の対象だけで、ノード上の物は何も変えない（ADR 0013 の 6）。外したノードは、plan のイベントログに `pruned` で残る。承認のない apply は何も外さない。宣言から物を消しただけで plan が「変更なし」になるときは、gitops は apply しない（in sync）ので、外れるのは、その宣言の次の apply か、`mamela approve <digest>` と `mamela apply <digest>` を手で実行したときである。一度きりの許可は、そのあいだも期限で終わる。Control Plane のホスト（保護されたノード）と、観測だけ（observe-only）のノードは、plan のときに、宣言にある物の許可もすべて外す（局所の安全）。
- **mamelet が revision を拒否したとき**（未知のメンバー、serial の巻き戻し、時計のずれ、署名の不一致など）、その理由は mamelet の報告（`Refused`）で Control Plane に届く。plan はそのノードの変更を Blocked にして、理由と直し方を示す（MAM-PLAN-0130）。許可は revision で届くので、拒否されているノードには、承認しても何も届かない。Control Plane のログにも、拒否が始まったとき・理由が変わったとき・終わったときに 1 行ずつ出る。
- **承認は追記する記録である。** 承認済みの plan をもう一度承認しても、承認者と期限は書き換わらず、先の承認が残る（その要求は event に残り、`mamela approve` は MAM-APR-0002 と表示する）。期限が切れた、または取り消された plan の承認は、横に新しい記録として加わる。
- **承認は取り消せる。** `mamela revoke <digest>` は承認を失効させ（承認の記録は残り、取り消しが別の記録と event として加わる）、以後の apply は、その承認が要る操作を行わない。実行中の apply も、まだ始めていない承認が要る操作の前で止まる（MAM-REC-0011。済んだことは戻らない）。
- **apply は、plan を作ったときの policy が、いま有効な policy と同じときだけ行う。** 承認は、そのときの policy の下での判断だからである。`mamela apply` と `mamela api` は、plan と同じ `--policy` のファイル（なければ内蔵の policy）と、site の Control Plane のホストの保護と `observe_only` から、いまの policy を求め、plan に保存した policy の digest と違えば何も実行せず（MAM-REC-0010）、plan し直すよう促す。plan に `--policy` を付けたなら、apply にも同じファイルを付ける。
- **削除は直前にもう一度観測する。** 削除は最後の段で、前の段（image の取り込みは数時間かかる）の間に対象が変わりうる。各削除の直前に世界を観測し直し、承認した plan の削除と同じ要求・対象・前提条件でなければ、何も消さずに止まる（MAM-REC-0002）。観測し直せなければ消さずに止まる（MAM-REC-0008）。
- Agent は署名不正、期限切れ、対象ノード不一致、未知の操作を拒否する。
- Provider credential、Agent secret、署名鍵は Resource Graph/ログに含めず、安全な権限境界で渡す。
- Rollback は best-effort。不可逆な OS / DB 操作は安全性を保証できない。
- Control Plane 自身の乗っ取り、管理者権限濫用、供給元侵害は WASM だけでは防げない。最小権限・監査・強制的な拒否ルールを合わせる。

### 7.1 プロバイダーの安全装置（ADR 0006）

安全装置は Mamela 本体ではなく、プロバイダーの契約の一部である。どのプロバイダーの作者も、自分の基盤に合わせて書け、Mamela が強制する。書き方は [provider-authoring.md](provider-authoring.md)。

| 仕組み | プロバイダーが書くもの | Mamela が強制すること |
|---|---|---|
| guard | 適用の前後の検査（読み取りだけ） | `mamela apply` と `mamela act` の前後に必ず呼ぶ。前の block があれば何も送らない。guard 用の読み取り専用の資格情報（`guard_token_id`）で送る。`mamela guard` で前だけを実行できる |
| 明示操作 | `explicit` の操作（削除、再起動）、`adopts` の操作（引き継ぎ）、その変更を作る `prepare` | diff は返せない。`mamela act --confirm <名前>` のときだけ、guard（前）、意図の記録（`explicit_operations`）、その 1 つの変更だけの許可での送信、guard（後）の順に行う。対象は作成の記録があるもの（引き継ぎは `adoptable` のもの）だけ |
| スクリプト | root などで人が実行する準備・片付け（ユーザー、トークン、権限） | 要求を一切送らせない。秘密を渡さない。`mamela provider script` で表示するだけで、実行しない |
| `late` | 遅く実行する変更の印 | その実行のほかのすべての変更の後に送る。何も許可しない |

site（`mamela.site.toml`、`mamela-site/v1`）は、どの基盤でも同じ規則だけを持つ。Control Plane、マシンのログイン、ネットワークの規則（MAM-SITE-0304）、1 台あたりの予算（MAM-SITE-0305）である。基盤ごとの値は `mamela.providers.toml` と宣言に置く。

### ビルドのサプライチェーン

- `emela build` は Pome の依存（`x/json` など）を取得し得る。Mamela では `Pome.lock` を必須とし（lock がなければ emela 自体がエラーにする）、依存は事前取得したキャッシュから、ネットワークなしでビルドする。`EMELA_POMEPROXY=off` と `EMELA_POME_CACHE` で実現でき、キャッシュにない依存はビルドが失敗する（ステップ 0 で確認済み。[emela-wasm.md](emela-wasm.md)）。
- **`emela build` はキャッシュの中身を `Pome.lock` の hash と照合しない**（中身を書き換えたキャッシュからでも、そのままビルドする。実測）。そのため評価の前に必ず `emela pome verify` を実行し、違えば何もビルドせずに止める（`MAM-EVAL-0103`）。キャッシュは `scripts/install-toolchain.sh` が proxy と sumdb を通して `.tools/pomes` に取得する。
- emela / wasmtime のバイナリは checksum を固定して導入する。

## 8. API / CLI（設計案）

~~~text
POST /v1/agents/enroll             # 一回限り短命 Bootstrap Token
GET  /v1/nodes/{id}/desired        # ETag による変更検出、将来 Long Poll
POST /v1/nodes/{id}/observations
POST /v1/nodes/{id}/events
POST /v1/nodes/{id}/heartbeat
~~~

初期登録では Token をノード番号（Proxmox の VMID、または Mamela が振る番号）と期待ノードに紐づけ、再利用を拒否。以降は mTLS。証明書は 1 年で、mamelet が残り 1/3 で `POST /v1/nodes/{id}/renew` により自分で更新する（登録の同一性は登録時の証明書の serial のままで、更新で変わらない。失効は再登録）。Node ID は URL だけでなく証明書主体と照合する。切れた証明書の救済、CA・署名鍵の限界、バックアップと復旧は [recovery.md](recovery.md)。

~~~bash
mamela get vms
mamela get nodes
mamela describe vm app-server
mamela plan                  # 読み取り専用。差分・判定・理由
mamela plan --replay <plan-id>
mamela explain MAM-POL-0102
mamela apply <plan-id>
mamela approve <plan-id>
mamela revoke <plan-id>
mamela events --node app-server
mamela reconcile app-server
~~~

CLI 名は `mamela`、Node Agent は `mamelet`（マシン内で動く小さな Mamela という意味）。上の CLI は設計案である。実装済みのコマンドは `mamela -h` で分かる（`eval`、`check`、`plan`、`approve`、`revoke`、`apply`、`guard`、`act`、`serve`、`controlplane bundle`、`controlplane enroll`、`provider`、`toolchain`）。既存のマシン（Mamela が作っていない、引き継いだもの）には seed がないので、`controlplane enroll` が書くスクリプトを人がマシンの上で root で実行して、mamelet を入れて登録する（[design/adopting-existing-machines.md](design/adopting-existing-machines.md)）。

## 9. Emela / WASM 技術方針

### 9.1 Emela v0.27 で確認できる事実（v0.29 でも同じ。違いは下の JSON の項）

upstream の README と `spec/targets/wasm.md`（`[target.wasm]`）より:

- `--target wasm` は `main.wasm` 一つだけを出力する。WASI 0.3 component で、`wasi:cli/run@0.3.0` を export し、`pub fn main` を呼ぶ。
- import は `wasi:cli/stdout`・`stderr`・`exit` が常に入る。実測では、stdout / stderr が使う型だけの interface `wasi:cli/types`（`error-code` 列挙のみ、関数なし）も入る（spec には書かれていない）。`wasi:cli/environment`、`wasi:random/random`、`wasi:clocks/system-clock` は、`Std.Env`・`Std.Random`・`Std.Clock` に到達したときだけ入る。HTTP サービスでない限り、それ以外は import しない。
- `Std.FileSystem`、`Std.Http` のクライアント、`Clock.sleep` は WASM ではまだ使えない。
- ユーザーが書く `@export(wasm, ...)` と `@external(wasm, ...)` は WASM ではコンパイルエラー。独自 WIT の宣言も未対応（upstream open question #56）。**ホストと関数単位でやり取りする手段は現時点でない。**
- `emela run` は `wasmtime run -S p3=y main.wasm` を実行する。Wasmtime 49 以上が必要。
- v0.26 で `Std.Bytes` が入った。
- JSON は 0.27 の std にはなかった。upstream の実験用 Pome `github.com/emela-lang/x/json` は v0.3.1（2026-11-09）で 0.27 に対応した（v0.3.0 は 0.26 向けで、0.27 ではコンパイルできない）。0.28 で `Std.Dynamic`・`Std.Json` が std に入り、`derive Encode, Decode` を書けるようになった（Mamela の Pome はまだ `x/json` を使う）。
- 終了コード: 正常 0、error が残れば 1（`error: ...` を stderr へ）、defect が残れば 101。
- 0.y の間はマイナー更新で破壊的変更があり得る（v0.27 でも `Exit` の移動など）。バージョン固定が前提。

### 9.2 受け渡し方式: `mamela-graph/v1`（JSON）

上記より、当面の ABI は **`wasi:cli/run` を実行し、stdout に書かれた JSON 1 文書を読む** 方式に決める。

- Emela 側は `x/json`（v0.3.1、`Json.to_string`）で書く。空白なし、キーは `Map` の順（ソート順）で、出力は決定的。`x/json` が 0.27 に対応するまでの間は `pome/mamela` に同じ形式の小さな書き出しを持っていたが、置き換えても Graph の digest は変わらなかった。`Std.Json`（0.28 から）に移るのは、`X.Dynamic` を受け取る Pome の API を変えるので、Pome の新しい版で行う。
- 文書は `{"schema":"mamela-graph/v1","resources":[...]}` の形。途中で切れた出力は JSON として不正になるため検出できる。
- 数値は整数だけを使う（浮動小数点の表記揺れを避ける）。単位はフィールド名で表す（`memoryMiB` など）。
- Go 側は `encoding/json/v2`（Go 1.27 で標準）で厳格にデコードする。未知のフィールド、重複キー、小数・指数表記の数値、不正な UTF-8、末尾の余分なデータ、未知の `schema` はすべて拒否する。
- 出力サイズに上限を設ける。stderr は診断として保存するが、Graph としては解釈しない。
- Go 側で正規化し直してから digest を取る。Emela の出力の並びに依存しない。
- JSON は `jq` などでそのまま読めるので、人が中身を確かめやすい。
- スキーマは [graph-schema.md](graph-schema.md)、理由コードは [reason-codes.md](reason-codes.md)。WIT による正式な ABI は、upstream が独自 WIT に対応してから再検討する。

### 9.3 評価のサンドボックス

1. `emela build --target wasm` を固定バージョンで実行する（ネットワークなし、lock 必須）。
2. Go が `main.wasm` のトップレベル import をバイナリから読み、`wasi:cli/stdout`・`stderr`・`exit`・`types`（いずれも `@0.3.0`）以外があれば評価せずに拒否する。読めない形式も拒否する。これにより env / random / clock を使った非決定的な評価も弾ける。
3. `wasmtime run -S p3=y` を子プロセスで直接起動する（`emela run` は経由しない）。`--dir`、ネットワーク、`--env` は渡さない。stdin は空にする。
4. 実行時間（`-W timeout`、既定 10 秒）、メモリ（`-W max-memory-size`、既定 256 MiB）、stdout（4 MiB）を制限する。`-S inherit-env=n,inherit-stdin=n,inherit-network=n,tcp=n,udp=n,allow-ip-name-lookup=n,http=n`、`-C cache=n` も付ける。
5. 終了コードが 0 以外、制限超過、JSON として不完全な出力は、すべて評価失敗として扱う。
6. Graph の `contentFrom`（`NodeFile`・`NodeK3sManifest` の中身を、宣言の Pome の中のファイルで指したもの）は、WASM ではなく Go が、Graph を検査する前に、評価した Pome のディレクトリから読む（相対パス、Pome の外・シンボリックリンク・通常のファイルでないもの・テキストでないものは断る、大きさの上限）。読んだ中身は `content` になり、正規形と digest は中身を書いた宣言と同じ（[graph-schema.md の「ファイルから取り込む」](graph-schema.md#ファイルから取り込むcontentfrom)、MAM-EVAL-0501〜0506）。WASM に渡すものは変えない。
7. emela のコンパイラ自体はネイティブに動くので、サンドボックスの外にある。ネットワークなし・空の環境変数・時間制限で動かすが、悪意あるソースに対する隔離は今後の課題（§13）。

### 9.4 その他

- Emela の Effect/Handler は構成生成とテストの能力制御に使い、実変更は Go 側に限定する。
- WASM 経路が塞がっても Reconciler を並行開発できるよう、Go 側に `mamela-graph/v1` の JSON を直接読むテスト用アダプタを持つ（同じデコーダを使う）。

## 10. 初回のマシン作成から OS 管理まで

1. Emela で、プロバイダーのマシン、Package、Service を宣言。
2. プロバイダーの作成の変更を承認し、作成の記録（作る前に決まる ID）を書いてから実行。テンプレートは使わず、固定したイメージ（sha256）を成果物として使う（ADR 0004。Proxmox の手順は mamela-proxmox）。
3. Mamela が作る seed（Agent の設定と一度きりの登録トークンを含む）を渡す。プロバイダーは seed の中身に触れない。Proxmox では NoCloud seed ISO を CD-ROM につなぎ、EC2 では user-data にする。マシンの起動は `late` の変更として、その実行のすべての作成の後に行う。
4. cloud-init で Agent を導入し、systemd に登録。
5. 一回限りの Token を使って Agent を Enrollment。
6. Agent が自ノードの署名済み Desired Revision を Pull。
7. APT / systemd 状態を観測し、許可された差分だけ実行。
8. 定期的にドリフトを観測し、許可範囲だけ継続修復。

## 11. 初期コード構成（予定）

~~~text
mamela/                   # 2026-11-11 の構成（ADR 0006 の後）
├── cmd/
│   ├── mamela/           # CLI / Control Plane
│   └── mamelet/          # Pull Node Agent (mamelet)
├── internal/
│   ├── api/
│   ├── graph/            # mamela-graph/v1 parser, canonicalization, digest
│   ├── component/        # WASM component import reader / allowlist
│   ├── evaluate/         # emela build / wasmtime sandbox / decode
│   ├── state/            # observation snapshots
│   ├── policy/           # Auto / ApprovalRequired / Denied
│   ├── apt/              # APT simulations, origins, version pins and change set digests
│   ├── plan/             # pure planner + human rendering
│   ├── store/            # SQLite
│   ├── reconcile/        # apply with journal, leases, re-observation
│   ├── site/             # mamela-site/v1 (Control Plane, guest login, network rules, budget)
│   ├── provider/host/    # runs untrusted providers: permits, guard, prepare, script
│   ├── provider/external/ # finds providers in the declaration's Pomes, mamela.providers.toml
│   ├── provider/node/    # mamelet as a provider (packages, services, k3s)
│   ├── provider/fake/    # in-memory provider with fault injection
│   ├── mamelet/          # the node agent
│   ├── cp/ seed/ noderev/
│   └── ...
├── provider/             # public: protocol, sdk, providertest, catalogs
├── pome/mamela/          # Mamela 用 Emela Pome（capability で宣言し、Graph を出力する）
├── pome/apt/             # APT の宣言と deb822 の書式
├── pome/k3s/             # k3s の宣言
├── scripts/              # install-toolchain.sh / check.sh
├── lab/local/            # 検証用の宣言（サイト固有値。gitignore）
├── examples/apt/ homelab/ ec2/ kv/ kv-demo/
├── docs/
└── README.md
~~~

各 Handler は Observe / Plan / Apply に分離する。依存方向はドメイン → Interface → Adapter とし、テストで偽 Provider と Fake Clock を差し込めるようにする。

## 12. MVP 完了条件

- Emela の宣言からマシンと nginx の Resource Graph を生成でき、同じ入力で 2 回評価して digest が一致する。
- 同じ Revision と Snapshot から同じ Plan digest が得られる（`--replay` で確認）。
- プロバイダー（Proxmox など）で Ubuntu のマシンを新規作成し、重複作成を防げる。
- cloud-init で Agent が自動登録し、mTLS で自ノードの構成を Pull。
- 承認済みパッケージだけ導入し、nginx の Service を Ready にする。
- nginx 手動停止後にドリフト検出・許可された再起動を行う。
- 無許可パッケージ、期限切れ/改ざん Revision、削除要求、`Foreign` リソースへの変更は実行されない。
- Control Plane/Agent の再起動中断後も、誤成功や重複実行を起こさず再観測できる。
- 検証環境で、プロバイダーの guard が、境界の外（Mamela 管理外のゲストなど）が実行前後で変わらないことを確かめる（[検証環境](lab.md)）。

## 13. 未決事項

- std の JSON への移行時期。upstream が独自 WIT に対応した後の正式 ABI。
- emela コンパイラ自体の隔離（コンテナ / 別ユーザー / VM 内でのビルド）。
- Node Agent のローカルキャッシュ方式と署名・証明書・鍵のライフサイクル。
- APT 操作の privilege separation と sandbox / 保守スクリプトの扱い。
- 固定した cloud image の更新の手順（新しい release の sha256 をどう確かめて catalog に入れるか。SHA256SUMS の署名の検証）。
- 宣言の所有権粒度（リソース単位 → 必要に応じフィールド単位）。
- SQLite の永続ストレージ・バックアップ・マイグレーション規約。
- 更新失敗・再起動時の確認と rollback をどこまで保証するか。

## 14. 参考資料

- [Emela repository](https://github.com/emela-lang/emela) / [Emela specification](https://github.com/emela-lang/emela/tree/main/spec) / [WASM target](https://github.com/emela-lang/emela/blob/main/spec/targets/wasm.md)
- [Wasmtime](https://docs.wasmtime.dev/)
- [WASI](https://github.com/WebAssembly/WASI)
- [cloud-init](https://cloudinit.readthedocs.io/)
- [Proxmox VE API](https://pve.proxmox.com/pve-docs/api-viewer/) / [User Management](https://pve.proxmox.com/wiki/User_Management)（Proxmox のプロバイダーは [mamela-proxmox](https://github.com/ieyoukan/mamela-proxmox)）
- [Kubernetes controllers](https://kubernetes.io/docs/concepts/architecture/controller/)

関連: [開発計画](development.md)、[検証環境](lab.md)、[SQLite 採用 ADR](adr/0001-sqlite.md)、[ADR 0006](adr/0006-proxmox-out-of-core.md)。
