//go:build smoke

package smoke

import (
	"os"
	"testing"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func TestMain(m *testing.M) {
	os.Exit(harness.Finish(m.Run()))
}

func TestSmoke(t *testing.T) {
	for _, lane := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"Login", testLoginFromSmokeCookie},
		{"Reads", testReadCommands},
		{"Attachments", testAttachmentSummaries},
		{"Mutations", testMutations},
		{"Files", testFiles},
		{"Organization", testOrganization},
		{"Inboxes", testInboxes},
		{"InboxWebhooks", testInboxWebhooks},
		{"DraftProtocol", testDraftProtocol},
		{"DraftPrivateFiles", testDraftPrivateFiles},
		{"DraftPagination", testDraftPagination},
		{"Drafts", testDrafts},
		{"DraftNativePublication", testDraftNativePublication},
		{"DraftPublication", testDraftPublication},
		{"DraftScheduling", testDraftScheduling},
		{"Search", testSearch},
		{"Monitoring", testMonitoring},
		{"FeedEventShapes", testFeedEventShapesMatchFixtures},
		{"FeedAndWatch", testFeedAppliesEventsAndReconcilesGap},
		{"Unjoined", testUnjoinedChannelReadAndRejoin},
		{"Crawl", testCrawlHydratesMemberConversations},
		{"Index", testIndexChunksEveryStoredMessage},
		{"Recovery", testDowntimeRepair},
		{"HistoryDays", testHistoryDaysRoundTrip},
		{"UnjoinedHistoryDays", testUnjoinedHistoryDaysRoundTrip},
		{"AgePurge", testAgePurge},
		// Purging discards the archive; no later lane must wait for it to refill.
		{"ArchivePurge", testArchiveFileAndPurge},
	} {
		t.Run(lane.name, lane.run)
	}
}
