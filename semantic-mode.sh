#!/bin/bash
# 切换 chatlog 语义模块的模型就绪组合，并重启服务。
# 用法: ./semantic-mode.sh embed|chat|both|off
#   embed : 只 embedding 就绪（ollama qwen3-embedding:8b）→ 建向量索引
#   chat  : 只 chat 就绪（ollama 本地 9b）→ 汇总 / 知识图谱
#   both  : 两者都就绪（内存压力大，慎用）
#   off   : 都不就绪（只保留 HTTP 查询）
set -euo pipefail

MODE="${1:-}"
PROJ="/Users/mass/Developer/Workflow/Chatlog/chatlog_alpha"
CFG="$HOME/.chatlog/chatlog-server.json"
ROOT="$HOME/Library/Containers/com.tencent.xinWeChat/Data/Documents/xwechat_files/wxid_8an6qqy382cc22_1677"
WORK="/Users/mass/Developer/Workflow/Chatlog/chatlog-work"
EMB_MODEL="qwen3-embedding:8b"
CHAT_MODEL="huihui_ai/qwen3.5-abliterated:9b"

case "$MODE" in
  embed) EMB_PROVIDER="ollama"; CHAT_PROVIDER="glm" ;;   # glm 无 key = chat 未就绪
  chat)  EMB_PROVIDER="glm";    CHAT_PROVIDER="ollama" ;; # glm 无 key = embedding 未就绪
  both)  EMB_PROVIDER="ollama"; CHAT_PROVIDER="ollama" ;;
  off)   EMB_PROVIDER="glm";    CHAT_PROVIDER="glm" ;;
  *) echo "用法: $0 embed|chat|both|off"; exit 1 ;;
esac

mkdir -p "$(dirname "$CFG")"
cat > "$CFG" <<EOF
{
  "semantic": {
    "enabled": true,
    "ollama_base_url": "http://127.0.0.1:11434",
    "embedding_provider": "$EMB_PROVIDER",
    "embedding_model": "$EMB_MODEL",
    "embedding_dimension": 4096,
    "chat_provider": "$CHAT_PROVIDER",
    "chat_model": "$CHAT_MODEL",
    "chat_max_tokens": 4096,
    "chat_temperature": 0.3,
    "enable_rerank": false,
    "realtime_index": true,
    "index_workers": 1
  }
}
EOF
echo "[mode=$MODE] embedding_provider=$EMB_PROVIDER chat_provider=$CHAT_PROVIDER"

pkill -f chatlog-serve 2>/dev/null || true
sleep 2
DATA_KEY=$(python3 -c "import json,sys;print(json.load(open(sys.argv[1]))['session/session.db']['enc_key'])" "$ROOT/all_keys.json")
CHATLOG_DATA_DIR="$ROOT" CHATLOG_DATA_KEY="$DATA_KEY" CHATLOG_WORK_DIR="$WORK" CHATLOG_HTTP_ADDR=127.0.0.1:5030 \
  nohup "$PROJ/bin/chatlog-serve" > /tmp/chatlog-serve.log 2>&1 &
echo "started pid=$!"
sleep 8
curl -s --max-time 5 http://127.0.0.1:5030/health >/dev/null && echo "health ok"

# 非 chat 模式：暂停知识图谱，避免它反复尝试 chat 抽取
if [ "$MODE" != "chat" ] && [ "$MODE" != "both" ]; then
  curl -s --max-time 10 -X POST "http://127.0.0.1:5030/api/v1/graph/pause?format=json" >/dev/null && echo "graph paused"
fi
