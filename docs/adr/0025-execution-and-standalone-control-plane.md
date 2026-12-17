# ADR 0025 — 単独で動く Control Plane と実行経路

- 状態　Proposed（2026-12-17）
- 関係　ADR 0003、0004、0006、0008、0012、0013、0018、0021、[0023](0023-generate-in-emela-decide-in-go.md)、[0024](0024-portable-capabilities-and-boundaries.md)
- 運用例　[単体運用とノード登録](../standalone.md)、[権限の付与](../../examples/access/README.md)

## 決定

`mamela` が Control Plane である。単一の SQLite、計画、承認、操作履歴、所有権、ポリシー、署名鍵とプロバイダーへの接続を持つ。CLI で直接操作できる。`mamela serve` はノードの登録と署名済み revision、報告の窓口になる。常時 Git を監視する機能を起動条件に含めない。

`mamelacd` は Git の望ましい状態を追う独立したクライアントである。GitHub トークンと自身の同期状態だけを持つ。必要な場合だけ `mamelacd units` で局所 API とクライアントの unit を追加する。ADR 0012 の配置手順のうち bundle に関する部分を更新する。API の制限、削除計画をそこで承認できないこと、承認の digest と Git の先頭の再確認は維持する。クライアントを止めても CLI、既存のノード配信、履歴の参照は継続できる。自動で新しい計画を作る契機は失われる。

### CP 自身の定義

`ControlPlane.Definition` は保護対象のホスト名、ノードから見た URL、待受アドレスを宣言する。オフライン評価器が stdout の `mamela-controlplane/v1` 一文書だけを読み、Go がフィールド、HTTPS、ポート、ループバックを検証する。`mamela controlplane render` がレビュー用 TOML を出力する。秘密、ファイルパス、承認、管理境界、実行先は Emela から設定できない。既存サイトを渡すと保護ホストの差し替えを拒否する。反映はホスト管理者の独立した作業とし、CP の自動置換や自身の権限変更は行わない。Graph ABI とノードの署名形式は変えない。

### 移植性の単位

実行可能な基準は [Recipe.web_server](../../examples/portable/src/recipe.emel) と [そのテスト](../../examples/portable/test/portable_test.emel) とする。レシピは `use Compute.Machines + Compute.Storage + Compute.Network` を受け取る。呼び出し側が placement と handler を選ぶ。ルートディスクの容量とアドレスはマシンの一部として各 provider の既存の Graph へ下げる。ハンドラーは `machine` に型を直接渡された場合も全制約を再検査する。

| 契約 | Proxmox の例 | EC2 の例 | 将来の GCP 実装の受け入れ条件 |
|---|---|---|---|
| machine → Mamela.Node | 設定済みテンプレートと VM | 明示した AMI と t3.medium | プロジェクト、ゾーン、イメージ、形状を外側で束縛し、指定値を満たすときだけ VM を宣言する |
| root_disk → RootDisk | 正の GiB 値を渡す | 8 GiB 未満は拒否 | 起動ディスクを GiB の要求と照合し、不一致は拒否する |
| address → Mamela.Network | DHCP または指定された固定 IPv4 | DHCP のみ | サブネットを明示し、未対応の割当を拒否する。外部 IP や公開ポートを追加しない |
| OS の設定 | 共通の Packages・Services | 同左 | 同じ Node を返し、同じ setup を使う |

GCP 列は仕様である。プログラム、カタログ、認証、API 接続を提供しない。適合テストでは同じレシピから、対応する直接宣言と同じ Graph、依存関係、必要権限が得られること、未対応の入力は評価時に失敗することを要求する。ディスクの独立したライフサイクル、オブジェクトストレージ、経路制御、Firewall、データ移行は別の契約とする。

### 実行先

サイトが node ごとに pull（既定）、ssh、local を選ぶ。設定済みの経路を名前順に整列して snapshot の bindingDigest に含める。サイトなしでの再利用や、宛先変更後の古い計画の適用を拒否する。秘密鍵の内容は記録しない。変更のない従来サイトは以前の digest を保つ。

1. plan は所有するマシンの観測対象を公開する。SSH も Local も起動しない。常駐しないノードは `mamela node observe` を契機に観測し、次の plan がその結果を使う。
2. apply は承認、登録、マシンと操作意図を検査して期限付き許可を登録する。SSH は固定された `/usr/local/bin/mamela node once`、Local は同じ Go の処理を呼ぶ。入力は node、VMID、登録、serial、操作 ID、試行番号だけである。
3. 対象ノードは状態を排他し、mTLS で最新の署名済み revision を取り、署名・同一性・有効期間・serial・操作と試行を検査する。未処理の別の操作があると拒否する。観測要求では操作しない。結果はノード側に保存し、CP が認証された報告を照合する。通信断は結果不明とし、別経路で再実行しない。
4. 常駐時の自動修復、オフライン時の修復、エージェント自身の更新には pull を使う。オンデマンド実行から任意のコマンド、別のノードへの再委任、認証情報の注入はできない。

### アプリケーションの権限

外部 provider の二つの kind が、既存のアプリ用 IAM ロールと既存ポリシーの関連、既存の Proxmox ユーザーと pool の非継承監査権限を表す。Go ホストは操作ごとに、運用者が選んだカタログの固定値、許容値と ID への束縛を検査する。provider の guard は運用者の許可した組だけに絞り、管理主体への付与を拒否する。実際の資格情報と管理主体の対応、既存ポリシーの内容と変更管理は運用者が独立に保証する。権限を設定する主体に自身の権限を広げる権限を与えない。

付与前、書き込み後、結果不明時に関係を再観測する。競合・不完全なリストは拒否する。既存の関係を引き取る操作、剥奪、ポリシー本文の作成・変更はない。宣言を消しても関係は残る。ADR 0024 のオフライン出力をそのまま投入する経路もない。
