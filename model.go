package main

// UserRequest is the body of POST /api/url/shorten. Format checks live in
// validateLongURL, so only presence is enforced here.
type UserRequest struct {
	LongURL string `json:"long_url" binding:"required"`
}
