package app

// User is the public representation of an account. Password hashes and other
// sensitive fields never leave the database layer.
type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	AvatarColor string `json:"avatarColor"`
	IsSystem    bool   `json:"isSystem,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
}

// Room is a public chat channel.
type Room struct {
	ID          int64  `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Message is a chat message together with the author that wrote it.
type Message struct {
	ID        int64  `json:"id"`
	RoomID    int64  `json:"roomId"`
	UserID    int64  `json:"userId"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"createdAt"`
	User      *User  `json:"user"`
}

// wsClientEvent is a message sent by a browser over the websocket.
type wsClientEvent struct {
	Type   string `json:"type"`
	RoomID int64  `json:"roomId,omitempty"`
	Body   string `json:"body,omitempty"`
}

// wsServerEvent is a message pushed by the server over the websocket.
type wsServerEvent struct {
	Type    string   `json:"type"`
	User    *User    `json:"user,omitempty"`
	Message *Message `json:"message,omitempty"`
	RoomID  int64    `json:"roomId,omitempty"`
	Online  []User   `json:"online,omitempty"`
	Users   []User   `json:"users,omitempty"`
	Text    string   `json:"text,omitempty"`
}
