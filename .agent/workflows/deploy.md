---
description: Synology NASへ最新のDockerイメージとcompose.ymlをSSHデプロイする
---

# Synology NAS デプロイ手順

ユーザーから「NASにデプロイして」等の指示を受けた場合、以下の手順で `scripts/deploy.sh` を実行する。

## 事前確認
1. リポジトリルートに `.env.deploy` が存在することを確認する（無い場合は `.env.deploy.example` を参考に作成を案内する）。
2. `git status` で未コミットの変更がないか、または最新イメージが GitHub Actions でビルド済みかを確認する。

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
