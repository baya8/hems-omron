---
description: Synology NASへ最新のDockerイメージとcompose.ymlをSSHデプロイする
---

# Synology NAS デプロイ手順

ユーザーから「NASにデプロイして」等の指示を受けた場合、以下の手順で `scripts/deploy.sh` を実行する。

## 事前確認
1. リポジトリルートに `.env.deploy` が存在することを確認する（無い場合は `.env.deploy.example` を参考に作成を案内する）。
2. `main` ブランチの直近のマージ済み PR と、GitHub Actions（`docker-build.yml`）の最新実行結果を確認する。
   ```bash
   gh pr list --state merged --base main --limit 3
   gh run list --branch main --workflow docker-build.yml --limit 3
   ```
   - **デプロイ実行条件**: `main` の最新実行が `completed` かつ `success`（`test` および `build-and-push` が成功し、最新 Docker イメージのプッシュが完了している状態）であること。
   - `compose.yml` やドキュメント類のみの変更で `docker-build.yml` が起動しなかった場合は、直近の `main` の実行が `completed` かつ `success` であればデプロイしてよい。
   - 実行中（`in_progress`）の場合は `gh run watch <RUN_ID>` 等で完了を待ってから実行する。
   - 失敗（`failure`）の場合はデプロイを実行せず、エラー内容をユーザーへ報告する。
3. ローカルで `git status` を確認し、想定外の未コミット変更がないか確認する。

## 実行手順

1. まず `--dry-run` で設定と SSH 接続を確認する（コンテナは操作しない）。
   ```bash
   ./scripts/deploy.sh --dry-run
   ```
2. 問題がなければ本番デプロイを実行する。
   ```bash
   ./scripts/deploy.sh
   ```
   古いイメージも削除したい場合は `--prune` を付ける。
   ```bash
   ./scripts/deploy.sh --prune
   ```

## 注意事項
- 機密情報（IPアドレス、SSH鍵パス、パスワード等）をドキュメントやログへ転記しないこと。
- 本番コンテナの再起動を伴うため、明示的なデプロイ指示なしに `--dry-run` なしで実行しないこと。
