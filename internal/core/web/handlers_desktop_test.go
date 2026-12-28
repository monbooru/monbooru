package web

import "testing"

func TestRunningJobNames_CoverEveryCancellableJob(t *testing.T) {
	for jobType := range cancelTitles {
		if _, ok := runningJobNames[jobType]; !ok {
			t.Errorf("%q has no running-job name", jobType)
		}
	}
}
