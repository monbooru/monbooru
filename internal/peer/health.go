package peer

// APIVersion moves on any change to /api/v1 a paired peer would trip
// over: a path or field gone, a status code or a vocabulary word changed.
// MinPeerAPI is the oldest peer API this side still drives.
const (
	APIVersion = 3
	MinPeerAPI = 1
)
