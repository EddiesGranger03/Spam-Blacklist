#!/bin/bash
# Chạy Kafka rồi tạo tài khoản, topic và ACL (idempotent: chạy lại mỗi lần khởi động không sao).
# Mật khẩu lấy từ biến môi trường (không bắt đầu bằng KAFKA_ để image không biến chúng thành thuộc tính broker).
set -euo pipefail

: "${VSF_KAFKA_SERVER_PASSWORD:?missing VSF_KAFKA_SERVER_PASSWORD}"
: "${VSF_KAFKA_AI_PASSWORD:?missing VSF_KAFKA_AI_PASSWORD}"

rm -f /tmp/vsf-kafka-ready
/etc/kafka/docker/run &
KAFKA=$!

BIN=/opt/kafka/bin
B=(--bootstrap-server 127.0.0.1:29092)

until "$BIN/kafka-broker-api-versions.sh" "${B[@]}" >/dev/null 2>&1; do
	kill -0 "$KAFKA" 2>/dev/null || exit 1
	sleep 1
done

user() { # user <name> <password>
	"$BIN/kafka-configs.sh" "${B[@]}" --alter --entity-type users --entity-name "$1" \
		--add-config "SCRAM-SHA-512=[iterations=8192,password=$2]" >/dev/null
}

topic() { # topic <name> <partitions> <retention ms>
	"$BIN/kafka-topics.sh" "${B[@]}" --create --if-not-exists --topic "$1" --partitions "$2" \
		--config retention.ms="$3" --config compression.type=lz4 >/dev/null
}

acl() { # acl <user> <operation...> -- <resource args...>
	local u=$1; shift
	local ops=()
	while [ "$1" != "--" ]; do ops+=(--operation "$1"); shift; done
	shift
	"$BIN/kafka-acls.sh" "${B[@]}" --add --allow-principal "User:$u" "${ops[@]}" "$@" >/dev/null
}

user vsf-server "$VSF_KAFKA_SERVER_PASSWORD"
user vsf-ai "$VSF_KAFKA_AI_PASSWORD"

# Như internal/aibus/kafka.go (topics).
topic check.requests 6 86400000
topic url.review.requests 3 259200000
topic url.review.verdicts 3 604800000
topic url.review.results 3 604800000

# Server: ghi nhật ký, link cho AI, kết quả cho AI; đọc nhật ký và kết luận; tạo topic của mình.
acl vsf-server Write Describe Read Create -- --topic check.requests
acl vsf-server Write Describe Create -- --topic url.review.requests
acl vsf-server Write Describe Create -- --topic url.review.results
acl vsf-server Read Describe Create -- --topic url.review.verdicts
acl vsf-server Read Describe -- --group vsf-request-log
acl vsf-server Read Describe -- --group vsf-ai-verdicts
acl vsf-server IdempotentWrite -- --cluster

# Bộ phận AI: chỉ nhận link và kết quả, chỉ gửi kết luận. Không đọc được nhật ký request, không gửi được link giả.
acl vsf-ai Read Describe -- --topic url.review.requests
acl vsf-ai Read Describe -- --topic url.review.results
acl vsf-ai Write Describe -- --topic url.review.verdicts
acl vsf-ai Read Describe -- --group ai- --resource-pattern-type prefixed
acl vsf-ai IdempotentWrite -- --cluster

touch /tmp/vsf-kafka-ready
echo "vsf: kafka users, topics and ACLs ready"

wait "$KAFKA"
