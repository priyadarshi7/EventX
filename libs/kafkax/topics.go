package kafkax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
)

// Retention of the topics this package owns. Dead letters hold event data, so they are not kept
// forever; they are kept long enough for a person to act, and an alert fires well before they go.
const (
	retryRetention  = 7 * 24 * time.Hour
	replayRetention = 7 * 24 * time.Hour
	auditRetention  = 365 * 24 * time.Hour
	// Kafka deletes whole segments, so a segment must roll often for retention to mean anything.
	segmentAge = 24 * time.Hour
)

type topicSpec struct {
	name      string
	retention time.Duration
}

func topicSpecs(cfg Config) []topicSpec {
	specs := []topicSpec{
		{DeadLetterTopic(cfg.Topic, cfg.Group), cfg.DeadLetterRetention},
		{ReplayTopic(cfg.Topic, cfg.Group), replayRetention},
	}
	for _, d := range cfg.RetryDelays {
		specs = append(specs, topicSpec{RetryTopic(cfg.Topic, cfg.Group, d), max(retryRetention, 2*d)})
	}
	return specs
}

// EnsureTopics creates this group's retry, dead-letter and replay topics with explicit retention,
// or corrects the retention of existing ones (an auto-created topic gets the broker default).
func EnsureTopics(ctx context.Context, cfg Config) error {
	cfg = cfg.withDefaults()
	cl, err := newClient(cfg.Brokers)
	if err != nil {
		return err
	}
	defer cl.Close()
	adm := kadm.NewClient(cl)

	partitions := int32(3)
	if details, err := adm.ListTopics(ctx, cfg.Topic); err == nil && details.Has(cfg.Topic) {
		partitions = int32(len(details[cfg.Topic].Partitions))
	}
	for _, s := range topicSpecs(cfg) {
		ms := strconv.FormatInt(s.retention.Milliseconds(), 10)
		seg := strconv.FormatInt(min(segmentAge, s.retention).Milliseconds(), 10)
		configs := map[string]*string{"retention.ms": &ms, "segment.ms": &seg}
		resp, err := adm.CreateTopic(ctx, partitions, -1, configs, s.name) // -1: the broker's replication factor
		if err == nil {
			err = resp.Err
		}
		if errors.Is(err, kerr.TopicAlreadyExists) {
			err = alter(ctx, adm, s.name, ms, seg)
		}
		if err != nil {
			return fmt.Errorf("topic %s: %w", s.name, err)
		}
	}
	return nil
}

func alter(ctx context.Context, adm *kadm.Client, topic, retention, segment string) error {
	resps, err := adm.AlterTopicConfigs(ctx, []kadm.AlterConfig{
		{Name: "retention.ms", Value: &retention},
		{Name: "segment.ms", Value: &segment},
	}, topic)
	if err != nil {
		return err
	}
	for _, r := range resps {
		if r.Err != nil {
			return r.Err
		}
	}
	return nil
}

// ensureAuditTopic gives the audit trail a long retention. Where the operator may not manage topics
// (a broker with ACLs) an administrator has already created it, so failures here are ignored: the
// audit WRITE that follows is what must succeed.
func ensureAuditTopic(ctx context.Context, adm *kadm.Client) {
	ms := strconv.FormatInt(auditRetention.Milliseconds(), 10)
	_, err := adm.CreateTopic(ctx, 1, -1, map[string]*string{"retention.ms": &ms}, AuditTopic)
	if errors.Is(err, kerr.TopicAlreadyExists) { // created by hand or auto-created: correct it
		_, _ = adm.AlterTopicConfigs(ctx, []kadm.AlterConfig{{Name: "retention.ms", Value: &ms}}, AuditTopic)
	}
}

// keepTopicsConfigured runs EnsureTopics until it works (the broker may not be up yet). On a broker
// with ACLs the service is not allowed to manage topics: an administrator provisions them, so an
// authorization failure ends the attempt instead of retrying forever.
func keepTopicsConfigured(ctx context.Context, cfg Config) {
	for attempt := 1; ctx.Err() == nil; attempt++ {
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := EnsureTopics(tctx, cfg)
		cancel()
		switch {
		case err == nil:
			return
		case errors.Is(err, kerr.TopicAuthorizationFailed) || errors.Is(err, kerr.ClusterAuthorizationFailed):
			slog.Info("not allowed to manage topics: assuming they are provisioned by an administrator")
			return
		}
		if ctx.Err() == nil {
			slog.Warn("could not configure retry and dead-letter topics yet", "attempt", attempt, "error", err)
		}
		sleepContext(ctx, min(time.Duration(attempt)*5*time.Second, time.Minute))
	}
}
