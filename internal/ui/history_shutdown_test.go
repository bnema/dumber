package ui

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/dumber/internal/application/usecase"
	"bnema.dev/dumber/internal/domain/entity"
	repomocks "bnema.dev/dumber/internal/domain/repository/mocks"
	"bnema.dev/dumber/internal/shared/syncdispatch"
)

// The test goroutine stands for the GTK thread: while it closes the recorder, no
// main-thread callback runs.
func TestCloseHistoryRecorder_SavesEverythingWithoutWaitingForTheMainThread(t *testing.T) {
	for name, saving := range map[string]bool{"idle recorder": false, "recorder already saving": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved []string
				firstSave := make(chan struct{})
				history := repomocks.NewMockHistoryRepository(t)
				history.EXPECT().FindByURL(mock.Anything, mock.Anything).Return(nil, nil)
				history.EXPECT().Save(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, entry *entity.HistoryEntry) error {
					if len(saved) == 0 && saving {
						<-firstSave
					}
					saved = append(saved, entry.URL)
					return nil
				})
				recorder := usecase.NewHistoryRecorderUseCase(history, nil)
				app := &App{
					deps:             &Dependencies{HistoryRecorderUC: recorder},
					postOnMainThread: func(string, func()) {},
					dispatchOnMainThread: func(label string, fn func()) syncdispatch.SyncDispatchResult {
						return syncdispatch.RunSynchronousDispatch(syncdispatch.SyncDispatchOptions{
							Label: label, Timeout: uiMainThreadDispatchTimeout, Dispatch: func(func()) {},
						}, fn)
					},
				}
				recorder.SetHistoryChangeSink(newHistoryChangeAdapter(app))

				var want []string
				visit := func(i int) {
					url := fmt.Sprintf("https://example.com/%d", i)
					want = append(want, url)
					recorder.RecordHistory(t.Context(), "pane", url)
				}
				visit(0)
				if saving {
					<-time.After(time.Second)
					synctest.Wait()
					close(firstSave)
				}
				for i := 1; i < 5; i++ {
					visit(i)
				}

				start := time.Now()
				if !saving {
					app.shutdownStarted.Store(true)
				}
				app.closeHistoryRecorder()
				require.Zero(t, time.Since(start))
				require.ElementsMatch(t, want, saved)
			})
		})
	}
}
