package backup

import (
	"context"
	"fmt"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/event"
	"go.laravel.com/mail"
	"go.laravel.com/notification"
	"go.laravel.com/number"
	"go.laravel.com/slack"
)

// Notification tells the addresses in BACKUP_NOTIFY_MAIL and the Slack
// webhook in BACKUP_NOTIFY_SLACK_WEBHOOK about one of the package's events.
type Notification struct {
	// Subject is the email's subject and the Slack message's title.
	Subject string
	// Lines are the message's body, one line each.
	Lines []string
	// Event is the event the notification is about, such as a
	// [BackupFailed].
	Event any
}

// Messages returns the email and the Slack message.
func (n Notification) Messages(notification.Routes) (notification.Messages, error) {
	body := strings.Join(n.Lines, "\n")

	return notification.Messages{
		Mail:     mail.Message{Subject: n.Subject, Text: body},
		Channels: []any{slack.Message{Text: slack.Markdownf("*%s*\n%s", n.Subject, body)}},
	}, nil
}

// routes returns the on-demand recipients of the package's notifications.
func (b *Backup) routes() []notification.Routes {
	var routes []notification.Routes
	for _, address := range b.cfg.NotifyMail {
		routes = append(routes, notification.Routes{"mail": mail.Addr(address)})
	}
	if b.cfg.NotifySlackWebhook != "" {
		routes = append(routes, notification.Routes{"slack": slack.Route{Webhook: b.cfg.NotifySlackWebhook}})
	}

	return routes
}

// emit dispatches the event, then sends its notification when it's a
// failure, or a success and NotifySuccess is on. A listener or a
// notification that fails is reported rather than returned, so it can't
// hide the outcome of the backup itself.
func (b *Backup) emit(ctx context.Context, e any) {
	if err := event.Dispatch(ctx, e); err != nil {
		laravel.Report(ctx, err)
	}
	routes := b.routes()
	if len(routes) == 0 {
		return
	}
	n, failure := b.notificationFor(e)
	if !failure && !b.cfg.NotifySuccess {
		return
	}
	if err := notification.Send[notification.Routes](ctx, n, routes...); err != nil {
		laravel.Report(ctx, err)
	}
}

// notificationFor returns the notification about e, and whether e is a
// failure.
func (b *Backup) notificationFor(e any) (Notification, bool) {
	name := b.cfg.Name
	switch e := e.(type) {
	case BackupSucceeded:
		return Notification{
			Subject: fmt.Sprintf("Successful new backup of %s", name),
			Lines: []string{
				fmt.Sprintf("A new backup of %s was stored on the %s disk at %s.", name, e.Disk, e.Path),
				fmt.Sprintf("Size: %s. Took %s.", number.FileSize(e.Size), e.Duration.Round(time.Second)),
			},
			Event: e,
		}, false
	case BackupFailed:
		where := "made"
		if e.Disk != "" {
			where = "stored on the " + e.Disk + " disk"
		}
		return Notification{
			Subject: fmt.Sprintf("Failed backup of %s", name),
			Lines:   []string{fmt.Sprintf("The backup of %s couldn't be %s.", name, where), "Error: " + e.Error},
			Event:   e,
		}, true
	case CleanupSucceeded:
		return Notification{
			Subject: fmt.Sprintf("Clean up of %s backups successful", name),
			Lines: []string{
				fmt.Sprintf("Deleted %d old backups of %s from the %s disk.", len(e.Deleted), name, e.Disk),
				fmt.Sprintf("%d backups are left, using %s.", e.Kept, number.FileSize(e.Size)),
			},
			Event: e,
		}, false
	case CleanupFailed:
		return Notification{
			Subject: fmt.Sprintf("Cleaning up the backups of %s failed", name),
			Lines:   []string{fmt.Sprintf("The old backups of %s on the %s disk couldn't be cleaned up.", name, e.Disk), "Error: " + e.Error},
			Event:   e,
		}, true
	case Unhealthy:
		return Notification{
			Subject: fmt.Sprintf("Important: the backups of %s are unhealthy", name),
			Lines:   append([]string{fmt.Sprintf("The backups of %s on the %s disk are unhealthy:", name, e.Disk)}, e.Problems...),
			Event:   e,
		}, true
	}

	return Notification{Subject: fmt.Sprintf("Backup event for %s", name), Event: e}, false
}
