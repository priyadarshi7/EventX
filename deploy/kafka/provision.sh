#!/bin/bash
# Creates eventX's topics (with retention) and its ACLs. Run by an ADMINISTRATOR, inside the broker
# container:  docker exec eventx-kafka-secure bash /provision/provision.sh
#
# The principle: each principal gets exactly what its code does. In particular no SERVICE may read a
# dead-letter topic or write a replay topic, so only the operator can inspect and replay failures.
set -euo pipefail

B=localhost:19192
K=/opt/kafka/bin
T=order.events
DAY=86400000

topic() { # name retention_ms
  "$K/kafka-topics.sh" --bootstrap-server "$B" --create --if-not-exists --topic "$1" \
    --partitions 3 --replication-factor 1 --config "retention.ms=$2" --config "segment.ms=$DAY" >/dev/null
}
allow() { "$K/kafka-acls.sh" --bootstrap-server "$B" --add "$@" >/dev/null; }

topic "$T" $((7 * DAY))
topic eventx.dlq.audit $((365 * DAY))
# Services that consume events. (payment does not: booking's saga commands it over gRPC, so it has
# no Kafka permissions at all.)
CONSUMERS="notification"
for svc in $CONSUMERS; do
  topic "$T.$svc.dlq" $((30 * DAY))
  topic "$T.$svc.replay" $((7 * DAY))
done
for delay in 1m 10m; do # the notification service's retry tiers
  topic "$T.notification.retry.$delay" $((7 * DAY))
done

# booking publishes events, and nothing else. This is the polling relay (OUTBOX_PUBLISHER=poll).
# TODO: Debezium (the default publisher) has no principal or ACLs on this secured broker yet.
allow --allow-principal User:booking --operation Write --operation Describe --topic "$T"

for svc in $CONSUMERS; do
  p="User:$svc"
  allow --allow-principal "$p" --operation Read --operation Describe --topic "$T"
  allow --allow-principal "$p" --operation Write --operation Describe --topic "$T.$svc.dlq"   # write, never read
  allow --allow-principal "$p" --operation Read --operation Describe --topic "$T.$svc.replay" # read, never write
  allow --allow-principal "$p" --operation Read --operation Write --operation Describe --topic "$T.$svc.retry." --resource-pattern-type prefixed
  allow --allow-principal "$p" --operation Read --operation Describe --group "$svc"
  allow --allow-principal "$p" --operation Read --operation Describe --group "$svc.retry-" --resource-pattern-type prefixed
  allow --allow-principal "$p" --operation Describe --group "$svc-dlq-replay" # for the backlog metric

  # the operator: look at dead letters, send them back, and record that it happened
  allow --allow-principal User:operator --operation Read --operation Describe --topic "$T.$svc.dlq"
  allow --allow-principal User:operator --operation Write --operation Describe --topic "$T.$svc.replay"
  allow --allow-principal User:operator --operation Read --operation Describe --group "$svc-dlq-replay"
done
allow --allow-principal User:operator --operation Write --operation Describe --topic eventx.dlq.audit

echo "provisioned: topics and ACLs"
