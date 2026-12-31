# プロジェクト文脈: OMRON 太陽光・分電盤計測システム連携

このファイルは、AIエージェントが本プロジェクトの特殊な仕様を即座に把握するためのコンテキスト指示書です。

## 1. プロジェクトの目的
オムロン製計測ユニット（MCSM-P03）から、ECHONET Lite および HTTP API を使用して、リアルタイムの電力データと過去の履歴データを取得・活用する。

## 2. 確定した技術仕様（重要）

### デバイス情報
- **IPアドレス:** (.env を参照)
- **メーカー:** オムロン (メーカーコード: `0000D5`)
- **機器構成:** 太陽光発電 (`0x0279`) ×2、分電盤計測 (`0x0287`) ×1

### リアルタイム取得 (ECHONET Lite)
標準的な `0xE0` 等が SNA (0x52) を返すため、以下の独自マッピングを使用する。
- **発電電力:** `0x0279-01` の `0xE0` (2byte, W)
- **主幹電力:** `0x0287-01` の `0xC6` (4byteのうち後半2byte, W) ※正=買電 / 負=売電
- **電圧:** `0x0287-01` の `0xC8` (4byte, 0.1V単位)
- **消費電力:** `発電電力 + 主幹電力` で算出

### 履歴取得 (HTTP API / CGI)
ECHONET Liteの履歴プロパティは書き込み禁止のため、Webサーバー経由で取得する。
- **エンドポイント:** `/getinfo.cgi`
- **デバイスID:** (.env を参照)
- **パラメータ:** `IG0` (発電), `ISI` (売電), `IBI` (買電)
- **算出:** `消費量 = IG0 + IBI - ISI`

## 3. トラブルシューティング済みの事項
- **WSL2通信:** Windowsファイアウォールで UDP 3610 ポートの受信許可が必須。
- **送信元ポート:** リクエスト送信元を `3610` に固定することでパケット詰まりを回避。
- **データ形式:** CGIのレスポンスは非標準なHTTPヘッダーを含むため、Goの `net/http` ではなく生の TCP (`net.Dial`) で取得する必要がある。

## 4. 現在のメインツール
- `omron_energy_tool.go`: リアルタイム監視 (`monitor`) と CSV保存 (`export`) を統合したツール。

## 5. 次回以降のタスク候補
- 取得したデータのグラフ化（Webダッシュボード化）。
- 毎日決まった時間に CSV を自動更新する常駐処理の実装。
- 30分ごとのリアルタイム値を記録し、欠落のない詳細ログを作成する機能。

## 6. バッチの結合テスト (`integration`)
`batch/usecase_integration_test.go` に、`integration` ビルドタグ付きの結合テストを配置している。実 MariaDB 10.11 とローカルのモック TCP サーバーを使い、`BatchProcessor` のユースケースを検証する。

### テストケース (`TestUsecase_FetchReFetchRetryAndBackfill` / `TestUsecase_AutoDiscoveryAndDBCachePersistence`)
- **初回取得（正常系）**: 24時間分のデータが `is_failed = FALSE`、`error_message = NULL`、`retried_at = NULL` で保存される。
- **正常データの再取得**: 正常な既存レコードを再取得して更新しても、`error_message` と `retried_at` が `NULL` のまま維持される。
- **取得失敗とリトライ復旧**: 取得失敗時に 24時間分が `is_failed = TRUE` で記録され、`RetryFailedDates` で再取得に成功すると `error_message = 'recovered'` と `retried_at` が設定される。`excludeDate` に指定された日付は除外され、`is_failed = TRUE` のまま残る。
- **バックフィル (`RunBackfill`)**: 取得済みの日付はスキップされ、未取得の日付のみ取得・保存される。また、バックフィル中の取得失敗は DB に記録されない。
- **自動探索とDBキャッシュ (`system_state`)**: 初期 IP が到達不能な場合に `Discoverer`（ARPキャッシュ → `solar-monitor` DNS → 物理 LAN `/24` の `.2`〜`.30` 完全直列 TCP:80 プローブ）で計測ユニットを特定し、`/getinfo.cgi` で本人確認のうえ `omron_last_ip` / `omron_last_mac` を `system_state` に保存する。次回起動時はキャッシュ IP へ直接接続し、探索が 0 回であることを検証する。

### 実行方法
- 環境変数 `TEST_DB_DSN` に MariaDB への接続文字列を設定したうえで、`go test -tags=integration -v ./batch/...` を実行する（未設定時は結合テストがスキップされる）。
- GitHub Actions（`.github/workflows/docker-build.yml`）の `test` ジョブでは、`mariadb:10.11` サービスを起動して自動で実行される。
