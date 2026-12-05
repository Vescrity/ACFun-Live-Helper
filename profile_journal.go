package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"aclivehelper/backend"
)

func (a *App) journalPath(uid int64) string {
	return filepath.Join(a.profile.dir, fmt.Sprintf("live-journal-%d.json", uid))
}

func (a *App) loadLiveJournal(uid int64) (backend.LiveJournalData, error) {
	data, err := os.ReadFile(a.journalPath(uid))
	if errors.Is(err, os.ErrNotExist) {
		return backend.LiveJournalData{}, nil
	}
	if err != nil {
		return backend.LiveJournalData{}, err
	}
	var journal *backend.LiveJournalData
	if err := json.Unmarshal(data, &journal); err != nil {
		return backend.LiveJournalData{}, err
	}
	if journal == nil {
		return backend.LiveJournalData{}, errors.New("直播记录文件为空")
	}
	return *journal, nil
}

func (a *App) saveLiveJournal(uid int64, journal backend.LiveJournalData) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return replaceProfileFile(a.journalPath(uid), data)
}
