# ADR 0024 — 共通のレシピと管理境界

- 状態　Proposed（2026-12-16）
- 関係　ADR 0006、0007、0008、0012、0013、0015、0017、0018、0021、0022、[0023](0023-generate-in-emela-decide-in-go.md)

ここでは提案する振る舞いと受け入れ条件を示す。コードのパス、コマンド、設定例は対応する実装 PR で検証する。

## 動機

同じアプリを別の基盤に置いても、パッケージとサービスの宣言は再利用したい。一方、VM を作る権限と、アプリがバケットに書き込む権限は別である。前者を持つ Mamela が自分の権限まで広げてはならない。また、宣言を変更できる人は同じ変更で `mamela.caps` も更新できる。運用者が独立に固定する上限が要る。

## 1. レシピの型と実際のリソース

共通のレシピ（`examples/portable/src/recipe.emel`） が受け取るのは Compute.Machines + Compute.Storage + Compute.Network（`pome/compute/src/lib.emel`）。マシン名、vCPU 数、メモリ（MiB）、ルートディスク（GiB）、OS を指定して `Mamela.Node` を得る。ハンドラー（`examples/portable/src/adapters.emel`） がプロバイダーの限定された effect を受け取り、既存の宣言へ変換する。root capability を扱う Pome は引き続き ADR 0018 の対象である。

| 同じレシピの要求 | Proxmox の例 | EC2 の例 |
|---|---|---|
| Ubuntu 24.04、2 vCPU、4096 MiB、32 GiB | サイトのテンプレートと VM。配置、pool、bridge は Proxmox 側で指定 | t3.medium。AMI、subnet、security group は利用者が明示 |
| 違う OS やサイズ | 構成のない OS は拒否。CPU、メモリ、ディスク値は VM に渡す | 例で扱えない CPU、メモリ、OS を拒否 |
| nginx の導入と起動 | 同じ `Mamela.Packages`、`Mamela.Services` を使う | 同左 |

AMI の内容、実際の空き容量、通信の到達性は宣言の評価だけでは証明できない。アダプターは HTTP の公開、鍵の配布やロールの付与を暗黙に行わない。別の capability は呼び出し側で個別に選ぶ。共通契約で表現できない詳細はプロバイダー固有の effect で明示する。同名オブジェクトを別基盤に切り替えても移行や所有権の移転は起こらない。旧オブジェクトは ADR 0013 による削除候補になり得るため、移行は別に計画する。

Graph の ABI は v1 / v2 のままである。VM とテンプレートの順序は既存の `after`、OS 内の対象は `node` を用いる。共通レシピと同じ内容を直接宣言した場合の Graph 一致を JS と WASM で検査する。

## 2. 利用者が決める三つのこと

| 概念 | 宣言・設定するところ | 強制と限界 |
|---|---|---|
| Capability | レシピの effect とプロバイダーのハンドラー | コンパイラが渡せる能力を制限する。Go が実際の Graph と宣言の制約を検証する |
| Boundary | Control Plane の管理者が管理するサイトの `[[boundary]]` | スタックごとの capability の上限、作成・変更・削除を許す範囲。設定のない従来サイトは挙動を維持する |
| Grant | アプリの主体、対象オブジェクト、許す操作の関係 | 生成例（`examples/grants`） はレビュー用のデータに限定する。Graph の `grants`（ADR 0022）や mamelet の期限付き操作許可には変換しない |

Identity は主体と実際の認証主体の対応を与え、Authorization は対象で許す操作を決める。Network、AuthenticatedHttp、RemoteAccess、Secrets は別に扱う。複数のクラウドをまたぐときも信頼関係、資格情報の供給と接続経路をそれぞれ明示する。今回の例は同じ名前の二つのバケットの中身を同期しない。

### 上限の固定と再検査

1. `mamela caps --boundary` は候補の TOML を標準出力に書く。管理者がリソース、操作、対象パス、条件、観測、エージェント操作を確認してサイトに入れる。最初の境界を設定すると、未登録スタックを拒否する。全スタック分を同時に用意する。通常の plan、apply、act、GitOps に境界を編集する API はない。
2. `plan` はサイトの値を解決した Graph から capability を計算し、観測前にサイトの上限と照合する。宣言側の `mamela.caps` も別に検査する。必要な資源やフィールドの下限には [declaration.require](../declaration-requirements.md) を併用する。
3. 実行候補ごとに操作名と変更区分を確認する。プロバイダーが送る予定の要求はホストの Catalog で再分類する。未分類の要求を拒否する。作成には `allow_create`、変更・再起動・ノード設定・明示操作には `allow_update`、削除とデータ喪失の恐れには `allow_delete` が必要で、複数に当たればすべてを要求する。設定を省いた値は false。候補の初期値は作成と変更が true、削除が false である。
4. 削除対象は新しい宣言から消える。上限に対象の種類、名前、プロバイダーと削除操作が残っているかを確認する。削除する場合も所有権、作成スタックとホストでの承認が必要である。境界内の `act` は明示操作が可能な宣言済みリソースに限る。中断後の `--recover` は再観測のみである。`health` と `claim` でも上限を確認し、作成履歴を変更する `claim --confirm` には `allow_update` を要求する。
5. スタックの境界を整列し、サイトの参照値と共に snapshot の既存の `bindingDigest` に含める。境界のないサイトの既存の形式を保つ。`apply` はサイトの欠落や変更を拒否し、保存した Graph・プロバイダー・plan を再検査する。サイト変更後は再計画する。

境界は追加の拒否条件である。既存の API の権限、送信時のカタログ照合、guard、所有権、policy、操作意図、承認、mamelet のローカル制約は独立に適用する。管理者はホスト上の設定・鍵・実行権限を宣言の作成者から分離し、同じサイトを使うよう Control Plane を構成する。ホストの管理者自身が別のサイトで新規に計画することや、既に配布した revision の失効までは制御しない。

### どこまでが上限か

比較単位は ADR 0021 の行である。行に含まれないファイル本文、API パラメーターの全値、動的に決まる対象、実際の ACL までは固定しない。運用時はプログラムとカタログの pin、信頼する Pome、予算や guard、プロバイダー自身のアクセス制御を別に設定する。site の参照先に秘密を書かない。書き出した候補や JSON に値が出る。

## 3. 実行経路を追う

`mamela eval` の Graph と `mamela caps --json` を digest とリソース ID で結ぶ。出力の `after` は順序、`machine` は実行先、`sources` はファイルから読んだフィールドの出典である。プロバイダーの操作ごとに `calls` と `needs` を出し、観測と guard の呼び出しを分ける。`--catalog` で指定した API ごとのファイルに照合できない呼び出しは `unclassified` と表示する。レビュー用のカタログ指定は plan や apply の設定に影響しない。

今回の操作、条件、承認の要否、対象の差分は観測後の `plan` にある。ヘルスは別の観測であり承認には使わない。Emela の呼び出し位置やレシピ名は現行 ABI からは復元できない。位置情報を加えるなら、信頼しない表示用の情報と承認対象を分離する。

## 4. 実行基盤と今後の変更

以下は初期案の範囲である。SSH・Local、CP の定義、既存 IAM ポリシーの付与と pool の監査権限、起動ディスクとアドレスの共通化については [ADR 0025](0025-execution-and-standalone-control-plane.md) を参照。

- ノードの承認済み操作から 操作許可（`internal/provider/node/ext.go`） を作り、mamelet への配送（`internal/provider/node/executor.go`） で登録、マシン ID、試行、期限を結び付ける。応答がないときに別経路で再実行しない。常駐しない運用でも `mamelet --once` には既存の登録・検証・記録が必要である。
- SSH と Local を独立の実行経路にするには、運用者による対象ホストと鍵の固定、登録の照合、同じ署名・期限・操作 ID の検証、オフライン時の拒否、二重実行防止と中断後の再観測を実装する。今回の構成で宣言に SSH 宛先や shell を書く機能は提供しない。
- S3 と Cloud Storage の例（`examples/grants`） は pure function で JSON を生成し、`go run ./examples/grants` は固定した WASM サンドボックスで実行し、Go が独立した期待値との完全一致を確認した場合だけ書き出す。実際に Grant を管理する場合はプロバイダー側で主体と対象の参照、許可する操作の完全な集合、既存ポリシーとの競合、拡大と失効を観測できる kind とカタログが必要である。制御用の認証主体への付与は独立して拒否する。現行の例に IAM を変更する経路はない。
- GCP の実行プロバイダー、Storage の作成と移行、Identity と各アクセス経路の共通 effect は、具体的な provider 契約と拒否・再試行テストが揃った単位で追加する。Planner の移行条件は ADR 0023 §4 に従う。
