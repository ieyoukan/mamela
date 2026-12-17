# Mamela を単独で使う

`mamela` は CLI と Control Plane を一つのバイナリで提供する。プロバイダーだけを使う場合は、ローカルの SQLite とプロバイダーの設定で運用できる。GitHub アカウント、`mamelacd`、`mamela api` は不要。ノードの管理には同じバイナリの `mamela serve` を起動する。動作の分担は [ADR 0025](adr/0025-execution-and-standalone-control-plane.md) にまとめた。

## 宣言から始める

次のコマンドはリポジトリ直下で実行する。評価と設定の出力だけを行う。

```sh
scripts/install-toolchain.sh
go build -o ./mamela ./cmd/mamela
./mamela eval --twice examples/portable
./mamela controlplane render examples/controlplane
./mamela controlplane render --site mamela.site.example.toml examples/controlplane
```

[CP の定義](../examples/controlplane/src/main.emel) では `host` が Mamela の変更対象から保護するマシン名、`url` がノードの接続先、`listen` が待受 IP とポートである。例はループバック専用。別ホストから接続するときは到達可能な HTTPS の名前と必要な待受 IP を選ぶ。最初の render は設定の一節、後者は既存サイトに対する完全な候補を標準出力に書く。入力に使ったサイトへ直接リダイレクトしない。現在のホスト、鍵の保存先、アドレス、予算、SSH の設定を確認して管理者がサイトを設置する。ホストを移すときは [復旧手順](recovery.md) も確認する。

プロバイダーを設定した自分の宣言は、同じデータベースを使って `mamela plan`、内容の確認、`mamela approve`、`mamela apply`、再計画の順で扱う。各コマンドが表示する digest を使う。Git に合わせて新しい計画を継続的に作る場合だけ [mamelacd を追加](gitops.md)する。`mamela controlplane bundle` は GitOps 用のユーザーと unit を作らない。

## ノードの実行方法を選ぶ

| 方法 | ノード側 | 起動契機 |
|---|---|---|
| 既定の pull | 常駐する mamelet | 定期観測、承認済みの変更、許可した修復 |
| ssh | Linux 上の `/usr/local/bin/mamela` | 固定した SSH 接続で観測または承認済みの一操作を起動 |
| local | Linux 上で実行中の `mamela` | 同じホストの観測または承認済みの一操作を起動 |

SSH と Local は登録したマシンが対象。どちらも CP へ mTLS 接続できる必要がある。Local でも管理対象の登録、所有権、CP ホストの保護は適用される。SSH で未登録のマシンにログインして任意の初期化処理を走らせる機能はない。

サイトに必要なノードだけ加える。以下は架空の設定例。

```toml
[[executor]]
node = "worker"
kind = "ssh"
host = "worker.example.invalid"
user = "mamela"
port = 22
identity_file = "/etc/mamela/secrets/worker"
known_hosts_file = "/etc/mamela/known_hosts"

[[executor]]
node = "local-worker"
kind = "local"
```

- SSH 鍵と確認済みのホスト鍵を管理者が設置する。bundle に SSH 鍵と known_hosts は入らない。接続先では指定した鍵を固定コマンド専用に制限する。ノード側で必要なローカル権限は運用者が用意する。自動の sudo はない。[OpenSSH の設定](https://man.openbsd.org/ssh_config)に従いホスト鍵照合を必須とし、agent 転送と対話入力を無効にしている。
- pull ノードの作成・登録を使わない場合、サイトの `controlplane.mamelet_binary` は省略できる。SSH と Local の初期構成にはデーモンもトークンも含めない。対象マシンには信頼済みの Linux 版 mamela を別途インストールする。
- 一つのノードにつき登録は一つ。既存の mamelet を稼働させたまま切り替えない。旧サービスを停止した後で、必要な場合だけ `controlplane enroll --reenroll` で新しい登録情報を作る。登録完了時に旧証明書が失効する。オンデマンド側に登録が残っている場合は上書きされないため、古い設定と状態を管理者が保全し、未完了の操作を確認してから切り替える。自動修復や mamelet 更新を必要とするノードでは pull を使う。

## 登録と観測

1. ホストで `mamela serve --site mamela.site.toml --db state.db` を起動する。所有するマシンを宣言して同じサイトと DB で plan し、観測用 revision を公開する。既存マシンは先に [所有権の確認と採用](design/adopting-existing-machines.md)を済ませる。
2. 管理者が `mamela controlplane enroll --site mamela.site.toml --db state.db --node worker --vmid 7001 --out /private/path/worker.json` を実行する。ID は実際の観測値を使う。ホスト名が異なるときは `--hostname` を指定する。SSH と Local では有効期限のある一度限りの登録情報が出力される。
3. ファイルを安全に届け、対象マシンで管理者が `mamela node enroll < /private/path/worker.json` を実行する。登録後は送信側と受信側のファイルを削除する。設定は `/etc/mamela/node.json`、証明書と操作履歴は `/var/lib/mamela-node` に残る。
4. ホストで `mamela node observe --site mamela.site.toml --db state.db --node worker` を実行し、再計画する。初回報告で判明する拡張や新しい観測項目は次の plan と observe で取得する。`mamela caps --json --site mamela.site.toml DIR` の各リソースの `executor` で選択を確認できる。
5. 承認後の apply が該当ノードを起動して報告を待つ。切断や期限切れでは結果を推測せず、再観測してから再計画する。定期修復や継続監視を必要とする場合は pull を選択する。
