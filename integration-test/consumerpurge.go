package main

// Integration scenario for removing a consumer that still has jobs: dispatch-pause, POST .../purge, DELETE consumer.
// Exit codes 150-159 are reserved for this scenario.

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

func consumerURL(channelID, consumerID string) string {
	return brokerBaseURL + "/channel/" + channelID + "/consumer/" + consumerID
}

func jobRowCount(db *sql.DB, channelID, consumerID string) int {
	count := 0
	err := db.QueryRow("SELECT COUNT(*) FROM job j JOIN consumer c ON j.consumerId = c.id WHERE c.channelId = ? AND c.consumerId = ?", channelID, consumerID).Scan(&count)
	exitIf(err != nil, 150, "could not count jobs: %v", err)
	return count
}

func purgeConsumerAPI(channelID, consumerID string) (int, int64, string) {
	status, _, body := doRequest(http.MethodPost, consumerURL(channelID, consumerID)+"/purge", "", consumerAuthHeaders())
	result := map[string]int64{}
	json.Unmarshal(body, &result)
	return status, result["deletedCount"], string(body)
}

func deleteConsumerAPI(channelID, consumerID string) (int, string) {
	status, header, body := doRequest(http.MethodGet, consumerURL(channelID, consumerID), "", nil)
	exitIf(status != http.StatusOK, 150, "GET consumer %s returned %d %s", consumerID, status, string(body))
	status, _, body = doRequest(http.MethodDelete, consumerURL(channelID, consumerID), "", map[string]string{headerUnmodifiedSince: header.Get(headerLastModified)})
	return status, string(body)
}

func testConsumerPurge() {
	log.Println("Starting consumer purge: remove a consumer with delivered and parked jobs")
	db := pauseTestDB()
	defer db.Close()
	channelID, doomed, bystander := "itest-purge", "itest-purge-a", "itest-purge-b"
	pauseTestChannel(channelID)
	pauseTestConsumer(channelID, doomed, "")
	pauseTestConsumer(channelID, bystander, "")
	doomedRecorder, bystanderRecorder := newDeliveryRecorder(), newDeliveryRecorder()
	consumerHandler[doomed] = doomedRecorder.handler()
	consumerHandler[bystander] = bystanderRecorder.handler()
	messageCount := func() int {
		count := 0
		db.QueryRow("SELECT COUNT(*) FROM message WHERE channelId = ?", channelID).Scan(&count)
		return count
	}

	// Delivered jobs alone block the delete: the pruner keeps them until retention, so this is the original bug
	exitIf(broadcastMessage(channelID, 5) != nil, 151, "broadcast failed")
	exitIf(!waitFor(30*time.Second, func() bool { return doomedRecorder.unique() >= 5 && bystanderRecorder.unique() >= 5 }), 151,
		"deliveries before purge: doomed %d/5, bystander %d/5", doomedRecorder.unique(), bystanderRecorder.unique())
	status, body := deleteConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusConflict || !strings.Contains(body, "/purge"), 152, "DELETE with delivered jobs returned %d %s, expected 409 pointing at /purge", status, body)

	status, _, body = purgeConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusConflict, 153, "purge without a pause returned %d %s, expected 409", status, body)
	exitIf(jobRowCount(db, channelID, doomed) != 5, 153, "refused purge deleted jobs: %d/5 left", jobRowCount(db, channelID, doomed))

	// While paused, new messages park; parked jobs block the delete too
	pauseConsumerAPI(channelID, doomed)
	exitIf(broadcastMessage(channelID, 3) != nil, 154, "broadcast failed")
	exitIf(!waitFor(30*time.Second, func() bool { return parkedCount(db, channelID, doomed) == 3 }), 154, "expected 3 parked jobs, found %d", parkedCount(db, channelID, doomed))
	exitIf(!waitFor(30*time.Second, func() bool { return bystanderRecorder.unique() >= 8 }), 154, "bystander received %d/8", bystanderRecorder.unique())
	status, body = deleteConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusConflict, 155, "DELETE with parked jobs returned %d %s, expected 409", status, body)

	status, deleted, body := purgeConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusOK || deleted != 8, 156, "purge returned %d %s, expected 200 with deletedCount 8", status, body)
	status, deleted, body = purgeConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusOK || deleted != 0, 156, "second purge returned %d %s, expected 200 with deletedCount 0", status, body)
	exitIf(jobRowCount(db, channelID, doomed) != 0 || parkedCount(db, channelID, doomed) != 0, 156, "jobs left after purge: job %d, parked %d",
		jobRowCount(db, channelID, doomed), parkedCount(db, channelID, doomed))
	exitIf(jobRowCount(db, channelID, bystander) != 8, 157, "purge touched another consumer: bystander has %d/8 jobs", jobRowCount(db, channelID, bystander))
	exitIf(messageCount() != 8, 157, "purge must leave messages for the pruner: %d/8 left", messageCount())

	status, body = deleteConsumerAPI(channelID, doomed)
	exitIf(status != http.StatusNoContent, 158, "DELETE after purge returned %d %s, expected 204", status, body)
	status, _, _ = doRequest(http.MethodGet, consumerURL(channelID, doomed), "", nil)
	exitIf(status != http.StatusNotFound, 158, "GET deleted consumer returned %d, expected 404", status)
	pauseRows := 0
	db.QueryRow("SELECT COUNT(*) FROM dispatch_pause p LEFT JOIN consumer c ON p.consumerId = c.id WHERE p.consumerId IS NOT NULL AND c.id IS NULL").Scan(&pauseRows)
	exitIf(pauseRows != 0, 158, "orphaned dispatch_pause rows after consumer delete: %d", pauseRows)

	// The channel keeps working for the remaining consumer
	exitIf(broadcastMessage(channelID, 2) != nil, 159, "broadcast after delete failed")
	exitIf(!waitFor(30*time.Second, func() bool { return bystanderRecorder.unique() >= 10 }), 159, "bystander received %d/10 after delete", bystanderRecorder.unique())
	exitIf(doomedRecorder.unique() != 5, 159, "deleted consumer received %d deliveries, expected only the first 5", doomedRecorder.unique())
	log.Println("Consumer purge test passed")
}

// Generated with assistance from Claude AI
