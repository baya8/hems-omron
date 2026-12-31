# OMRON 太陽光・分電盤計測システム連携バッチ

本プロジェクトは、オムロン製計測ユニット（MCSM-P03）から電力データを自動取得し、MariaDBへ保存・Grafanaで可視化するためのシステムです。

## 1. システム構成

- **言語:** Go 1.25+
- **データベース:** MariaDB 10.11
- **可視化ツール:** Grafana
- **インフラ:** Docker / Docker Compose (Synology NAS 等のコンテナ環境を想定)
- **タイムゾーン:** すべてのコンテナおよびプログラムで `Asia/Tokyo` (JST) を使用

### アーキテクチャ図
```
[オムロン計測ユニット] <--- (TCP/CGI API) --- [Go バッチコンテナ]
                                              |
                                              v
[Grafana (可視化)] <--- (SQL) --- [MariaDB (蓄積)]
```

## 2. 主な機能

- **自動履歴取得**: 毎日 AM 1:00 に起動し、前日分の1時間ごとの電力データ（発電量、消費量、売電量、買電量）を取得します。
- **一括取得（バックフィル）**: 過去（2017/09/01〜）のデータを一括で取り込むことが可能です。
- **自動スキップ & リトライ**: すでに正常取得済みのデータはスキップし、過去に失敗したデータ（`is_failed=TRUE`）のみを自動的に再取得します。
- **安全な自動 IP 探索 & DB キャッシュ**: DHCP 変更やルーター交換で計測ユニットに接続できない場合のみ、既存 ARP キャッシュ → ホスト名（`solar-monitor`）名前解決 → 同一 `/24` 内の `.2`〜`.30` 完全直列 TCP:80 プローブの順で探索し、`/getinfo.cgi` による本人確認後に MariaDB の `system_state` テーブルへ IP / MAC をキャッシュします。
- **データ永続化**: 計測ユニット内のデータ消去に備え、MariaDBに長期保存します。
- **可視化**: Grafana を使用して、時系列グラフや統計表示が可能です。

## 3. ディレクトリ構成

- `batch/`: Go言語によるバッチ処理のソースコード
  - `main.go`: エントリポイント、設定読み込み
  - `processor.go`: メインロジック（バックフィル、リトライ、個別処理）
  - `db.go`: データベース操作（CRUD、`system_state` キャッシュ、JST処理）
  - `omron.go`: 計測ユニットとの通信（非標準HTTP/TCP通信、探索フォールバック）
  - `discovery.go`: 安全な段階的 IP 自動探索（ARP キャッシュ / DNS / 直列 TCP プローブ）
  - `models.go`: データ構造体の定義
- `compose.yml`: マルチコンテナ（DB, Grafana, Batch）の定義
- `.env`: 環境変数設定（認証情報、接続先IP等）
- `docker/`: 実行環境設定
  - `Dockerfile`: バッチ実行用コンテナのビルド設定
  - `init.sql`: データベース初期化スクリプト

## 4. データベース仕様

本システムでは、電力データ用の `energy_data` テーブルと、接続先キャッシュ用の `system_state` テーブルを使用します。

### 4.1 `energy_data` テーブル
- `date`, `hour`: 主キー（日付、時間）
- `gen_1`〜`gen_2`: 各パワーコントローラの発電量(Wh)
- `gen_total`: 合計発電量(Wh)
- `consumption`: 消費電力量(Wh)
- `selling`, `buying`: 売電量、買電量(Wh)
- `is_failed`: 取得失敗フラグ（成功時は `FALSE`, 失敗時は `TRUE`）
- `error_message`: 失敗時のエラー内容（成功/復旧時は `recovered`）

### 4.2 `system_state` テーブル
- `state_key`: 主キー（`omron_last_ip`, `omron_last_mac` 等）
- `state_value`: キャッシュされた値
- `updated_at`: 更新日時 (JST)

## 5. セットアップと実行

### 5.1 環境設定
`.env.sample` ファイルを `.env` にコピーして編集し、各設定値を入力してください。
```env
MARIADB_ROOT_PASSWORD=<YOUR_ROOT_PASSWORD>
MARIADB_DATABASE=omron_energy
MARIADB_USER=<YOUR_DB_USER>
MARIADB_PASSWORD=<YOUR_DB_PASSWORD>

OMRON_IP=<YOUR_OMRON_IP>
OMRON_DEVICE_ID=<YOUR_DEVICE_ID>
# 任意（未設定時は自動学習 & デフォルト値 30 を使用）
# OMRON_MAC=<YOUR_OMRON_MAC>
# OMRON_SCAN_MAX_HOST=30

GRAFANA_ADMIN_PASSWORD=<YOUR_GRAFANA_PASSWORD>
```

### 5.2 起動方法
```bash
# DBとGrafanaを常時起動
docker compose up -d

# バッチをビルド
docker compose build batch
```

### 5.3 データの取得
```bash
# 前日分を取得（通常の定期実行用）
docker compose run --rm batch

# 過去データを一括取得（すでに取得済みの日は自動スキップされます）
docker compose run --rm batch /omron_batch -start 20170901
```

### 5.4 Synology NAS へのデプロイ
1. テンプレートから `.env.deploy` を作成し、接続先情報を設定します（`.env.deploy` は `.gitignore` 対象です）。
   ```bash
   cp .env.deploy.example .env.deploy
   ```
2. `main` ブランチの直近のマージ済み PR と、GitHub Actions（`docker-build.yml`）のビルドが `completed` / `success` で完了していることを確認します（最新 Docker イメージがビルド・プッシュ済みであることがデプロイの前提条件です）。
   ```bash
   gh pr list --state merged --base main --limit 3
   gh run list --branch main --workflow docker-build.yml --limit 3
   ```
3. `--dry-run` で設定と SSH 接続を確認します（コンテナ操作は行いません）。
   ```bash
   ./scripts/deploy.sh --dry-run
   ```
4. 問題がなければデプロイを実行します（不要イメージを削除する場合は `--prune` を付けます）。
   ```bash
   ./scripts/deploy.sh
   ```

## 6. Grafana での可視化

1. `http://(サーバーのIP):3000` にアクセス（初期ID/PW: `admin/(設定したPW)`）。
2. Data Source に `MySQL` を追加。
   - Host: `db:3306`
   - Database: `omron_energy`
   - User/PW: `omron_user/omron_password`
### 6.1 基本の時系列グラフ（1時間ごと）
```sql
SELECT
  UNIX_TIMESTAMP(date + INTERVAL hour HOUR) AS time,
  gen_total AS "発電量(Wh)",
  consumption AS "消費量(Wh)",
  buying AS "買電(Wh)",
  selling AS "売電(Wh)"
FROM energy_data
WHERE $__timeFilter(date + INTERVAL hour HOUR)
ORDER BY time
```

### 6.2 累計（積算）グラフ
期間内でのエネルギーの蓄積を確認したい場合は、以下のウィンドウ関数を使用したクエリを使用してください。
```sql
SELECT
  UNIX_TIMESTAMP(time) AS time,
  SUM(gen_total) OVER (ORDER BY time) AS "累計発電(Wh)",
  SUM(consumption) OVER (ORDER BY time) AS "累計消費(Wh)",
  SUM(buying) OVER (ORDER BY time) AS "累計買電(Wh)",
  SUM(selling) OVER (ORDER BY time) AS "累計売電(Wh)"
FROM (
  SELECT
    date + INTERVAL hour HOUR AS time,
    gen_total, consumption, buying, selling
  FROM energy_data
  WHERE $__timeFilter(date + INTERVAL hour HOUR)
) AS sub
ORDER BY time
```
※ Grafana のパネル設定で **"Graph styles" > "Fill opacity"** を上げ、**"Stacking and null value" > "Stacking"** を `Normal` に設定すると、より視覚的に分かりやすい積算グラフになります。

## 7. 免責事項

- **リバースエンジニアリング**: 本ソフトウェアは、オムロン製計測ユニット（MCSM-P03）の非公開APIおよび通信プロトコルをリバースエンジニアリングして開発されたものです。
- **無保証**: 本ソフトウェアの使用により生じたいかなる損害（データの消失、機器の故障、電気料金の計算不一致等）について、開発者は一切の責任を負いません。
- **メーカー非公式**: 本プロジェクトはオムロン株式会社とは一切関係のない個人の開発物です。メーカーのアップデートにより動作しなくなる可能性があります。

## 8. 保守・特殊仕様

- **通信プロトコル**: オムロンのCGI APIは標準的なHTTPヘッダーを返さないため、Goの `net/http` ではなく `net.Dial` による生のTCP通信でデータを取得しています。
- **リトライロジック**: バッチ実行時に `is_failed=TRUE` のレコードを自動検出し、再取得を試みます。
- **自動 IP 探索の安全設計**:
  - ブロードキャスト・ICMP（`ping`）・並列スキャンは一切使用せず、1回のバッチ起動につき探索は最大1回までです。
  - 通常時は DB キャッシュ（`omron_last_ip`）または `.env` の `OMRON_IP` に直接接続するため、探索パケットは送信しません。
  - 接続失敗時は `ARP キャッシュ（0パケット）` → `solar-monitor DNS 解決` → `物理 LAN 同一 /24 の .2〜.30 完全直列 TCP:80 プローブ（並列度1・タイムアウト200ms・間隔100ms）` の順に探索し、`/getinfo.cgi` による本人確認を通過した IP のみ採用します。
  - 物理 LAN のサブネットおよび `/proc/net/arp` を参照するため、`batch` コンテナは `network_mode: host` で動作し、MariaDB は `127.0.0.1:3306` のみに公開しています（外部 LAN からは引き続き遮断）。
