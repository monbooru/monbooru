package relations

import (
	"database/sql"
	"errors"
	"slices"

	"github.com/monbooru/monbooru/internal/db"
)

// DuplicateCandidateDetails inspects what a duplicate relationship between
// originalCandidate and dupCandidate would resolve to before saving:
// which image will be the group's effective original, and whether any
// non-original member across both sides holds unique tags or sources to copy.
func (s *Service) DuplicateCandidateDetails(originalCandidate, dupCandidate int64) (effectiveOriginal int64, hasUniqueTags bool, hasUniqueSources bool, err error) {
	origGroup, origGroupOriginal, err := s.candidateGroup(originalCandidate)
	if err != nil {
		return 0, false, false, err
	}
	dupGroup, dupGroupOriginal, err := s.candidateGroup(dupCandidate)
	if err != nil {
		return 0, false, false, err
	}

	survivorOriginal := origGroupOriginal
	if dupGroup != 0 && (origGroup == 0 || dupGroup < origGroup) {
		survivorOriginal = dupGroupOriginal
	}
	effectiveOriginal = originalCandidate
	if survivorOriginal != 0 && survivorOriginal != dupCandidate {
		effectiveOriginal = survivorOriginal
	}

	allMembers, err := db.QueryIDs(s.db.Read, `
		SELECT image_id FROM dup_group_members WHERE group_id IN (?, ?)
		UNION SELECT ?
		UNION SELECT ?`,
		origGroup, dupGroup, originalCandidate, dupCandidate,
	)
	if err != nil {
		return 0, false, false, err
	}

	var dupMemberIDs []int64
	for _, id := range allMembers {
		if id != effectiveOriginal {
			dupMemberIDs = append(dupMemberIDs, id)
		}
	}
	if len(dupMemberIDs) == 0 {
		return effectiveOriginal, false, false, nil
	}

	rc := s.tags.RatingCategoryID()
	placeholders, args := db.InPlaceholders(dupMemberIDs)
	if err := s.db.Read.QueryRow(`SELECT EXISTS (SELECT 1 FROM image_tags it
		LEFT JOIN tags t ON t.id = it.tag_id
		WHERE it.image_id IN (`+placeholders+`)
		  AND `+copyableTagRule("?")+`)`,
		append(slices.Clone(args), rc, rc, effectiveOriginal)...).Scan(&hasUniqueTags); err != nil {
		return 0, false, false, err
	}
	if err := s.db.Read.QueryRow(`SELECT EXISTS (SELECT 1 FROM image_sources s
		WHERE s.image_id IN (`+placeholders+`)
		  AND `+copyableSourceRule("?")+`)`,
		append(args, effectiveOriginal, effectiveOriginal)...).Scan(&hasUniqueSources); err != nil {
		return 0, false, false, err
	}
	return effectiveOriginal, hasUniqueTags, hasUniqueSources, nil
}

func (s *Service) DuplicateOriginalOf(imageID int64) (int64, error) {
	_, original, err := s.candidateGroup(imageID)
	return original, err
}

func (s *Service) candidateGroup(imageID int64) (group, original int64, err error) {
	err = s.db.Read.QueryRow(`
		SELECT m.group_id, g.original_image_id
		FROM dup_group_members m
		JOIN dup_groups g ON g.id = m.group_id
		WHERE m.image_id = ?`, imageID,
	).Scan(&group, &original)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return group, original, err
}
