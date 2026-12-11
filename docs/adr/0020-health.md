# ADR 0020 — 健康（health）を、基盤を知らない形で見続ける

- 状態: Proposed（2026-12-10）
- 日付: 2026-12-10
- 対象: ADR 0006（本体は基盤を知らない）、0010・0012・0014（mamelacd、push での同期、commit status）、0016（ノード拡張）、0019（既存の k3s。Ready・etcd・版上げの失敗の記録）

## 文脈

今、「健康」は場当たりにしかない。

- `NodeK3sExisting` の Ready と etcd（`internal/ext/k3sexisting`）は、版上げの関門として読むだけである。
- mamelet が報告しない（MAM-PLAN-0110）、観測が古い（MAM-PLAN-0201）は、plan の状態として出る。
- `NodeService` が動いていないことは、plan の差分（running: false -> true）として出る。
- プロバイダーの guard の警告（Proxmox の PVE-0002、quorum）は、apply の前後と `mamela guard` に出る。

どれも、plan を読んだ人にしか見えない。誰も見続けず、知らせない。運用者（一人、家の lab。mamelacd で `sync = "push"`、`pull_requests = false`。トークンは Contents: read と Commit statuses: read and write だけ）は、k3s に限らない健康を、続けて見たい。

## 決定

### 1. 資源ごとの健康の値

健康は、資源ごとに次の形をとる（`internal/health`）。

- **状態:** `ok`（すべきことをしている）、`degraded`（動いているが、人が見るべきことがある）、`unhealthy`（すべきことをしていない）、`unknown`（分からない）。
- **理由:** 安定した理由コード（`MAM-HEALTH-*`、プロバイダーの `PVE-*` など）と、短い文（300 文字まで）。

同じ資源について複数の出どころが言えば、一つにまとめる。状態は悪いほう、理由はすべて（悪いほうが先）。順位は `unknown < ok < degraded < unhealthy` とする。`unknown` を最も低くするのは、「何も言わない出どころ」（古いプロバイダー）が、ほかの出どころの言うこと（mamelet が報告している）を消さないためである。宣言全体の状態も同じ規則で、すべてが `unknown` のときだけ `unknown` になる。

健康は、plan と同じ入力（宣言、観測の snapshot、policy）と、plan に入らない二つ（プロバイダーが言う健康、guard の結果）からの純関数である。時刻は snapshot の `AsOf` だけを使う。map の順に依らない。

### 2. 出どころ

**(a) プロバイダー:** `protocol.Observed` に省略できる `health`（状態と理由）を足す。プロバイダーが返す結果は host が厳格に読む（知らない member は拒否する）ので、新しいプロバイダーが古い Mamela に `health` を返すと、観測が失敗する。そのため、host は `ObserveParams.health = true` で「読む」と伝え、プロバイダーはそのときだけ返す。プロバイダーの SDK は知らない member を無視して読むので、古いプロバイダーは何もしない。返さないプロバイダーの資源は `unknown`（MAM-HEALTH-0001）になる。プロバイダーが返した値は確かめる。知らない状態は `unknown`（MAM-HEALTH-0003）、コードの形でない理由は表示しない、理由は 8 つまで。観測を失敗にはしない。

host は、受け取った `health` を観測から外して、別に持つ（`external.Runtime.Health`）。snapshot に入れない（`state.AddProvided` も外す）。

**(b) ノード拡張:** `plan.Planner` に `Health` を足す。拡張は、mamelet の報告から資源の健康を言う。`k3s-existing` は、版上げの関門が読むのと同じ観測を写す。

| 観測 | 健康 |
|---|---|
| k3s が動いていない | unhealthy（MAM-HEALTH-1001） |
| Kubernetes の node が Ready でない（server から見て） | unhealthy（1002）。どの server も node を挙げない: degraded |
| server が自分の etcd を読めない | unhealthy（1003） |
| etcd のメンバーに healthy でないものがある | 過半数が healthy なら degraded、そうでなければ quorum を失っているので unhealthy（1004） |
| etcd のメンバーが宣言の server と違う | degraded（1005） |
| 版上げの失敗の記録 | degraded（1006）。クラスタは動くが、人が記録を消すまで版上げは止まる |
| mamelet が k3s を観測できない | unknown（1007） |

`k3sexisting` の変更は、新しいファイル（`existing_health.go`）と登録の 1 行だけにした。etcd の読み方は別の変更（`fix/k3s-existing-etcd`）で書き直されるので、`EtcdState` の `Error`・`Membership`・`HealthyCount`・`Names` だけを使う。

**(c) 本体の規則（基盤を知らない）:**

- **mamelet:** 宣言が何か（パッケージ、サービス、拡張の資源）を置く、Mamela が作ったマシン。止まっている: unknown（MAM-HEALTH-0103）。revision を拒んでいる: degraded（0104）。一度も報告せず、起動から `SilentAgentAfter`（15 分）を過ぎた: unhealthy（0101、MAM-PLAN-0110 と同じ判断）、過ぎていない: unknown（0105）。最後の報告が policy の `maxObservationAgeSeconds` より古い: unhealthy（0102）。健康はマシンの資源（`TestVM web`）に付き、プロバイダーの言うこととまとめる。
- **サービス:** `running` と宣言した `NodeService` が動いていない: unhealthy（0201）。入っていない: unknown（0202）。観測が新しくない: unknown（0002）。止めると宣言したサービスは判断しない（違いは plan のもの）。
- **guard:** 各プロバイダーの guard の結果。warn: degraded（0301）、block: unhealthy（0302）、実行できない: unknown（0303）。プロバイダーごとの項目（`guard <provider>`）になる。guard を実行するのは `mamela health` と API の health だけで、plan は実行しない（plan の健康の要約に guard はない）。

### 3. 秘密とアドレスを出さない

健康の理由は、plan が出ない所（commit status、webhook）にも出る。すべての理由を `health.Redact` に通す。ADR 0019 の 3 と同じ規則（IPv4・IPv6 は `<address>`、URL・名前解決・接続・証明書の名前のホスト名は `<host>`、ループバックは残す）に、次を足した。

- 私的なドメイン（`.internal`、`.local`、`.lan`、`.home`、`.arpa` など）の名前は `<host>`。
- `token`、`password`、`secret`、`api_key`、`authorization`、`cookie` の後の値と、`Bearer`・`Basic` の後の値、k3s の token の形（`K10...::...`）は `<redacted>`。
- 1 行にし、見えない文字は書き出し（`safetext.Escape`）、300 文字で切る。

ホスト名を完全には見分けられない（`hv-a` のような、ドットのない名前は残る）。宣言の名前（ノード名）は plan にも出るので、残してよい。

### 4. plan の digest に入れない

健康は plan の digest に入れない。plan の構造体にも、API の plan の文（`Planned.Text`）にも入れない。

- 承認は digest に結び付く。健康が digest に入ると、同じ変更の plan が、健康が揺れるたびに別の digest になり、承認と「同じ plan が戻ってくる」の数え方（`planShape`、MAM-GIT-0101）が崩れる。
- 健康は何も決めない。決めないものが、決めるもの（承認）の識別子を変えてはいけない。
- プロバイダーの健康を snapshot から外すのも同じ理由である（snapshot の digest は plan の入力）。

`mamela plan` は、plan の後に、同じ観測からの健康の要約（guard なし）を表示する。plan の文の外である。

### 5. 見る手段

- **`mamela health [--json] <pome-dir>`:** 評価し、観測し（プロバイダーの読み取り、mamelet の最後の報告）、guard を実行し（読み取りだけ）、健康を計算する。plan を保存せず、mamelet に何も publish せず、承認・apply をしない。終了コードは、degraded か unhealthy なら 1。`--json` は `mamela-health/v1`。
- **局所 API `POST /v1/health`（`{tree, dir}`）:** `mamela health` と同じ処理。新しい権限はない。API は、これまでどおり状態・資格情報・明示操作を出さない。API の版（`mamela-api/v1`）は変えない（足しただけ）。古い API は 404 を返し、新しい mamelacd は MAM-HEALTH-0402 を 1 度だけログに出して、健康を見ないで動き続ける。古い mamelacd は新しい API の health を呼ばないので、何も変わらない。

### 6. mamelacd が見続ける

`health_interval`（既定 10 分、`"0"` で止める）ごとと、apply のすぐ後に、ブランチの先頭の各宣言の健康を API に聞く。信頼しない先頭、評価できない先頭（`untrusted`、`error`、`eval-retry`）は聞かない。

1. **commit status:** 先頭に、deploy の `mamela/<dir>` とは別の context `mamela/health: <dir>` を付ける。ok と unknown は success、degraded と unhealthy は failure。description は 140 文字までの要約（`unhealthy: web/nginx: service nginx on web is declared running and does not run (MAM-HEALTH-0201); +2 more`）。同じ description を同じ commit に 2 度は付けない。Commit statuses の権限だけで動く。
2. **ログ:** 状態の変わり目（ok -> unhealthy、戻る）を 1 度だけ出す。同じ状態の間は何も出さない。チェックできないときも、同じ理由は 1 度だけ。
3. **`mamelacd status`:** 各宣言の健康、いつからか、最後に見た時刻、悪い理由、通知の状況を出す。健康が悪くても `PROBLEM` にしない（終了コードは mamelacd 自身の健康のまま）。
4. **通知（任意）:** `notify_webhook_file` に webhook の URL（秘密として扱う。トークンと同じく 0600）を置くと、状態の変わり目を JSON で POST する。`content`（Discord）と `text`（Slack）に同じ 1 行、ほかに `repo`・`dir`・`commit`・`state`・`previous`・`since`・`summary`・`reasons`。
   - 新しい状態は、`notify_settle`（既定 30 分、`"0"` ですぐ）続いてから送る。`unhealthy` は待たない（追記、下の「運用で分かったこと」）。
   - 宣言ごとに、通知の間を 5 分あける。その間に揺れたら、5 分後の状態を 1 度だけ送る（すでに送った状態に戻っていれば送らない）。
   - 失敗は、次の poll 以降に 1 分おきに、5 回まで送り直す。新しい変わり目で数え直す。poll は失敗にしない。
   - https か、ループバックへの http だけに送る。リダイレクトは追わない。URL はどのエラーにも出さない。ファイルは送るたびに読み直す（再起動なしで入れ替えられる）。
   - 設定がなければ、commit status とログだけ。
   - 健康が良い状態で始まったときは送らない。悪い状態で始まったときは送る。

### 7. 健康は何も決めない

健康は、承認しない、止めない、apply しない。plan・policy・guard・承認がこれまでどおり唯一の関門である。commit status の `mamela/health: <dir>` が failure でも、`mamela/<dir>` の同期は進む（ブランチ保護の必須チェックにしないことを勧める）。self_heal は、ずれの plan（観測の差分）を基にし、健康を基にしない。

## 検討したが採らなかったもの

- **健康を plan の digest に入れる:** 4 のとおり。
- **plan の status（`blocked`・`waiting`）を健康とみなす:** 承認待ちや依存待ちは健康ではない。「止めたサービスが動いていない」は、ずれ（plan）でもあり、健康（unhealthy）でもある。両方に出す。
- **`unknown` を `ok` より悪いとする:** 古いプロバイダー一つで、宣言全体がいつも `unknown` になる。
- **mamelacd が自分で観測する:** mamelacd は資格情報も状態も持たない（ADR 0012）。API に頼む。
- **新しい API の版（`mamela-api/v2`）:** 足しただけで、古い組み合わせは 404 で見分けられる。版を変えると、古い mamelacd が新しい mamela と動かなくなる。
- **健康で自動的に直す（再起動など）:** 再起動は明示操作で、人が確かめる（ADR 0006）。健康は知らせるだけ。

## 未決

- Discord の webhook が、知らない member（`state` など）を含む JSON を受け付けるかは、実物で確かめていない（Slack は無視する）。断られるなら、`content` だけの形を選べるようにする。
- guard の実行は、プロバイダーの API への読み取りを増やす（`health_interval` ごとに 1 回）。重いプロバイダーには、guard を外す設定（API の health の引数）が要るかもしれない。
- 健康の履歴（いつ何回悪くなったか）は持たない。今の状態と、いつからか、だけである。
- 本体の規則の閾値（15 分、`maxObservationAgeSeconds`）は plan と同じものを使う。健康だけの閾値は設けていない。

## 運用で分かったこと

- **閾値の前後で揺れる健康（2026-12-11）:** Proxmox のホストの空きメモリが guard の最小値（PVE-0201、2048 MiB）の前後を行き来し、guard の warn が degraded と ok を 10〜40 分ごとに往復して、往復のたびに通知が届いた。5 分の間隔では、10 分ごとの確認の揺れを抑えられない。新しい状態が `notify_settle`（既定 30 分）続いてから送ることにした。commit status とログは確認ごとに今の状態のままで、通知だけを待たせる。`unhealthy`（すべきことをしていない）は待たずに送る。
