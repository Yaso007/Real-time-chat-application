/* global WebSocket, fetch */
(() => {
  "use strict";

  /* ── Helpers ───────────────────────────────────────────────────────── */

  const $ = (selector) => document.querySelector(selector);

  const els = {
    authScreen: $("#auth-screen"),
    appScreen: $("#app-screen"),
    tabLogin: $("#tab-login"),
    tabRegister: $("#tab-register"),
    authForm: $("#auth-form"),
    authTitle: $("#auth-title"),
    authSubtitle: $("#auth-subtitle"),
    displayNameField: $("#display-name-field"),
    displayName: $("#display-name"),
    username: $("#username"),
    password: $("#password"),
    togglePassword: $("#toggle-password"),
    authError: $("#auth-error"),
    authSubmit: $("#auth-submit"),
    authSubmitLabel: $("#auth-submit-label"),
    authFootnote: $("#auth-footnote"),

    sidebar: $("#sidebar"),
    sidebarClose: $("#sidebar-close"),
    roomList: $("#room-list"),
    roomCount: $("#room-count"),
    meAvatar: $("#me-avatar"),
    meName: $("#me-name"),
    meUsername: $("#me-username"),
    logoutButton: $("#logout-button"),

    menuButton: $("#menu-button"),
    membersButton: $("#members-button"),
    membersPanel: $("#members-panel"),
    membersClose: $("#members-close"),
    drawerScrim: $("#drawer-scrim"),

    roomName: $("#room-name"),
    roomDescription: $("#room-description"),
    connectionPill: $("#connection-pill"),
    connectionLabel: $("#connection-label"),
    avatarStack: $("#avatar-stack"),

    messages: $("#messages"),
    typingBar: $("#typing-bar"),
    composer: $("#composer"),
    messageInput: $("#message-input"),
    emojiButton: $("#emoji-button"),
    emojiPicker: $("#emoji-picker"),
    sendButton: $("#send-button"),

    onlineCount: $("#online-count"),
    memberList: $("#member-list"),
    toast: $("#toast"),
  };

  const EMOJIS = [
    "😀", "😂", "🥹", "😍", "😎", "🤔",
    "👀", "🔥", "✨", "💜", "🙌", "👏",
    "🎉", "🚀", "☕", "🌙", "💡", "✅",
    "🙏", "😅", "🤝", "💬", "🫶", "😮",
    "😢", "🍕", "🎧", "🌊", "🌈", "⭐",
    "💯", "👋", "🤯", "🥳", "😴", "🧠",
  ];

  class ApiError extends Error {
    constructor(message, status) {
      super(message);
      this.name = "ApiError";
      this.status = status;
    }
  }

  const state = {
    user: null,
    rooms: [],
    currentRoomId: null,
    currentRoom: null,
    messages: [],
    online: [],
    unread: new Map(),
    typing: new Map(),
    loadingRoom: false,
    requestToken: 0,
    authMode: "login",
    ws: null,
    reconnectAttempts: 0,
    reconnectTimer: null,
    typingTimer: null,
    lastTypingSent: 0,
    hasConnected: false,
    loggedOut: true,
    emojiOpen: false,
    toastTimer: null,
  };

  const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  /* ── API ───────────────────────────────────────────────────────────── */

  async function api(path, options = {}) {
    const { headers, ...rest } = options;
    const response = await fetch(path, {
      credentials: "same-origin",
      ...rest,
      headers: {
        "Content-Type": "application/json",
        ...(headers || {}),
      },
    });

    const text = await response.text();
    let data = {};
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = {};
      }
    }

    if (!response.ok) {
      if (response.status === 401 && state.user) {
        handleUnauthenticated();
      }
      throw new ApiError(data.error || `Request failed (${response.status})`, response.status);
    }
    return data;
  }

  /* ── Auth ──────────────────────────────────────────────────────────── */

  function setAuthMode(mode) {
    if (mode !== "login" && mode !== "register") return;
    state.authMode = mode;
    const isRegister = mode === "register";

    els.tabLogin.classList.toggle("is-active", !isRegister);
    els.tabRegister.classList.toggle("is-active", isRegister);
    els.tabLogin.setAttribute("aria-selected", String(!isRegister));
    els.tabRegister.setAttribute("aria-selected", String(isRegister));

    els.displayNameField.hidden = !isRegister;
    els.displayName.required = isRegister;
    els.password.autocomplete = isRegister ? "new-password" : "current-password";

    els.authTitle.textContent = isRegister ? "Create your account" : "Welcome back";
    els.authSubtitle.textContent = isRegister
      ? "Pick a name, grab a seat. It only takes a few seconds."
      : "Sign in and pick up where you left off.";
    els.authSubmitLabel.textContent = isRegister ? "Create account" : "Sign in";
    els.authFootnote.innerHTML = isRegister
      ? 'Already have an account? <button id="switch-link" type="button">Sign in</button>'
      : 'New to Pulse? <button id="switch-link" type="button">Create an account</button>';

    hideAuthError();

    window.setTimeout(() => {
      if (!els.authScreen.hidden) {
        (isRegister ? els.displayName : els.username).focus({ preventScroll: true });
      }
    }, 60);
  }

  function showAuthError(message) {
    els.authError.textContent = message;
    els.authError.hidden = false;
    els.authError.classList.remove("shake");
    void els.authError.offsetWidth;
    els.authError.classList.add("shake");
  }

  function hideAuthError() {
    els.authError.hidden = true;
    els.authError.textContent = "";
  }

  function setAuthBusy(busy) {
    els.authSubmit.disabled = busy;
    els.authSubmit.setAttribute("aria-busy", String(busy));
    const isRegister = state.authMode === "register";
    els.authSubmitLabel.textContent = busy
      ? isRegister ? "Creating account…" : "Signing in…"
      : isRegister ? "Create account" : "Sign in";
  }

  function showAuth(message = "") {
    state.loggedOut = true;
    els.appScreen.hidden = true;
    els.authScreen.hidden = false;
    document.title = "Pulse — a calmer place to chat";

    setAuthMode("login");
    if (message) {
      showAuthError(message);
    } else {
      hideAuthError();
    }

    window.setTimeout(() => {
      if (!els.authScreen.hidden) els.username.focus({ preventScroll: true });
    }, 120);
  }

  function teardownSession() {
    if (state.reconnectTimer) {
      window.clearTimeout(state.reconnectTimer);
      state.reconnectTimer = null;
    }
    if (state.ws) {
      state.ws.close(1000, "signed out");
      state.ws = null;
    }

    state.user = null;
    state.rooms = [];
    state.currentRoomId = null;
    state.currentRoom = null;
    state.messages = [];
    state.online = [];
    state.unread.clear();
    state.typing.clear();
    state.requestToken += 1;
    state.loadingRoom = false;
    state.hasConnected = false;
    state.connection = "connecting";

    closeDrawers();
    closeEmoji();
    els.roomList.replaceChildren();
    els.memberList.replaceChildren();
    els.avatarStack.replaceChildren();
    els.messages.replaceChildren();
    els.typingBar.replaceChildren();
    els.onlineCount.textContent = "0";
    els.roomCount.textContent = "0";
    els.messageInput.value = "";
    autoGrow();
    updateSendButton();
  }

  function handleUnauthenticated() {
    if (!state.user) return;
    state.loggedOut = true;
    teardownSession();
    showAuth("Your session expired. Please sign in again.");
  }

  async function onAuthSubmit(event) {
    event.preventDefault();
    if (els.authSubmit.disabled) return;

    const isRegister = state.authMode === "register";
    const username = els.username.value.trim();
    const password = els.password.value;
    const displayName = els.displayName.value.trim();

    if (isRegister && !displayName) {
      showAuthError("Please add a display name.");
      els.displayName.focus();
      return;
    }
    if (!username) {
      showAuthError("Please enter a username.");
      els.username.focus();
      return;
    }
    if (!password) {
      showAuthError("Please enter a password.");
      els.password.focus();
      return;
    }
    if (isRegister && password.length < 8) {
      showAuthError("Passwords need at least 8 characters.");
      els.password.focus();
      return;
    }

    hideAuthError();
    setAuthBusy(true);

    try {
      const payload = isRegister
        ? { username, displayName, password }
        : { username, password };
      const { user } = await api(
        isRegister ? "/api/auth/register" : "/api/auth/login",
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
      );

      els.authForm.reset();
      await enterApp(user);
      if (!state.loggedOut) {
        const firstName = user.displayName.split(/\s+/)[0];
        toast(isRegister ? `Welcome to Pulse, ${firstName}!` : `Welcome back, ${firstName}.`);
      }
    } catch (error) {
      if (state.loggedOut) {
        showAuthError(error.message || "Something went wrong. Please try again.");
      }
    } finally {
      setAuthBusy(false);
    }
  }

  async function logout() {
    state.loggedOut = true;
    if (state.ws) {
      state.ws.close(1000, "signed out");
      state.ws = null;
    }
    try {
      await api("/api/auth/logout", { method: "POST" });
    } catch {
      // The local session is cleared regardless.
    }
    teardownSession();
    showAuth();
    toast("Signed out. See you soon.");
  }

  async function enterApp(user) {
    state.user = user;
    state.loggedOut = false;

    renderMe();
    els.authScreen.hidden = true;
    els.appScreen.hidden = false;

    try {
      const { rooms } = await api("/api/rooms");
      state.rooms = Array.isArray(rooms) ? rooms : [];
    } catch (error) {
      if (state.loggedOut) return;
      toast(error.message || "Could not load channels.");
      state.rooms = [];
    }

    renderRooms();
    connectWebSocket();

    if (state.rooms.length > 0) {
      await selectRoom(state.rooms[0].id, { force: true });
    } else {
      state.loadingRoom = false;
      renderMessages();
    }
  }

  /* ── Account & presence rendering ──────────────────────────────────── */

  function initials(name) {
    const parts = String(name || "?").trim().split(/\s+/).filter(Boolean);
    if (parts.length === 0) return "?";
    if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
    return (parts[0][0] + parts[parts.length - 1][0]).toUpperCase();
  }

  function paintAvatar(element, user) {
    element.textContent = initials(user.displayName);
    element.classList.toggle("is-system", Boolean(user.isSystem));
    if (user.avatarColor) {
      element.style.setProperty("--tone", user.avatarColor);
    }
    element.title = user.displayName;
  }

  function renderMe() {
    const user = state.user;
    if (!user) return;
    paintAvatar(els.meAvatar, user);
    els.meName.textContent = user.displayName;
    els.meUsername.textContent = `@${user.username}`;
  }

  function setOnline(users) {
    state.online = Array.isArray(users) ? users : [];
    els.onlineCount.textContent = String(state.online.length);
    renderMembers();
    renderAvatarStack();
  }

  function renderMembers() {
    els.memberList.replaceChildren();

    if (state.online.length === 0) {
      const empty = document.createElement("li");
      empty.className = "member";
      empty.style.color = "var(--muted)";
      empty.textContent = "No one else is here yet.";
      els.memberList.append(empty);
      return;
    }

    for (const user of state.online) {
      const item = document.createElement("li");
      item.className = "member";

      const avatar = document.createElement("span");
      avatar.className = "avatar";
      paintAvatar(avatar, user);

      const copy = document.createElement("span");
      copy.className = "member-copy";
      const name = document.createElement("strong");
      name.textContent = user.displayName;
      const handle = document.createElement("span");
      handle.textContent =
        state.user && user.id === state.user.id ? `@${user.username} · you` : `@${user.username}`;
      copy.append(name, handle);

      item.append(avatar, copy);
      els.memberList.append(item);
    }
  }

  function renderAvatarStack() {
    els.avatarStack.replaceChildren();
    const shown = state.online.slice(0, 4);
    for (const user of shown) {
      const avatar = document.createElement("span");
      avatar.className = "avatar";
      paintAvatar(avatar, user);
      els.avatarStack.append(avatar);
    }
    if (state.online.length > shown.length) {
      const more = document.createElement("span");
      more.className = "stack-more";
      more.textContent = `+${state.online.length - shown.length}`;
      els.avatarStack.append(more);
    }
  }

  /* ── Rooms ─────────────────────────────────────────────────────────── */

  function renderRooms() {
    els.roomList.replaceChildren();
    els.roomCount.textContent = String(state.rooms.length);

    for (const room of state.rooms) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "room-button";
      button.dataset.roomId = String(room.id);
      button.setAttribute("aria-label", `Open #${room.slug}`);
      if (room.id === state.currentRoomId) {
        button.classList.add("is-active");
      }

      const hash = document.createElement("span");
      hash.className = "hash";
      hash.textContent = "#";

      const name = document.createElement("span");
      name.className = "room-name";
      name.textContent = room.name;

      button.append(hash, name);

      const unread = state.unread.get(room.id) || 0;
      if (unread > 0 && room.id !== state.currentRoomId) {
        const badge = document.createElement("span");
        badge.className = "unread-badge";
        badge.textContent = unread > 99 ? "99+" : String(unread);
        button.append(badge);
      }

      els.roomList.append(button);
    }
  }

  function renderHeader(room) {
    if (!room) return;
    els.roomName.textContent = room.name;
    els.roomDescription.textContent = room.description;
    els.messageInput.placeholder = `Message #${room.slug}`;
    document.title = `#${room.slug} · Pulse`;
  }

  function mergeMessages(primary, secondary) {
    const seen = new Set();
    const merged = [];
    for (const message of [...(primary || []), ...(secondary || [])]) {
      if (!message || seen.has(message.id)) continue;
      seen.add(message.id);
      merged.push(message);
    }
    merged.sort((a, b) => a.id - b.id);
    return merged;
  }

  async function selectRoom(roomId, { force = false } = {}) {
    roomId = Number(roomId);
    if (!force && roomId === state.currentRoomId) {
      closeDrawers();
      return;
    }

    const room = state.rooms.find((item) => item.id === roomId);
    if (!room) return;

    state.currentRoomId = roomId;
    state.currentRoom = room;
    state.messages = [];
    state.unread.delete(roomId);
    state.typing.clear();
    state.loadingRoom = true;
    state.requestToken += 1;
    const token = state.requestToken;

    renderRooms();
    renderHeader(room);
    renderMessages();
    renderTyping();
    closeDrawers();
    closeEmoji();

    if (state.ws && state.ws.readyState === WebSocket.OPEN) {
      state.ws.send(JSON.stringify({ type: "join", roomId }));
    }

    try {
      const data = await api(`/api/rooms/${roomId}/messages`);
      if (token !== state.requestToken) return;

      state.currentRoom = data.room || room;
      state.messages = mergeMessages(data.messages, state.messages);
      state.loadingRoom = false;

      renderHeader(state.currentRoom);
      renderMessages();
      scrollToBottom("instant");
      els.messageInput.focus({ preventScroll: true });
    } catch (error) {
      if (token !== state.requestToken) return;
      state.loadingRoom = false;
      renderMessages();
      if (!state.loggedOut) toast(error.message || "Could not load messages.");
    }
  }

  /* ── Messages ──────────────────────────────────────────────────────── */

  function formatTime(milliseconds) {
    return new Date(milliseconds).toLocaleTimeString([], {
      hour: "numeric",
      minute: "2-digit",
    });
  }

  function dayKey(milliseconds) {
    return new Date(milliseconds).toDateString();
  }

  function dayLabel(milliseconds) {
    const date = new Date(milliseconds);
    const today = new Date();
    const yesterday = new Date();
    yesterday.setDate(today.getDate() - 1);

    if (date.toDateString() === today.toDateString()) return "Today";
    if (date.toDateString() === yesterday.toDateString()) return "Yesterday";

    return date.toLocaleDateString([], {
      month: "long",
      day: "numeric",
      year: date.getFullYear() === today.getFullYear() ? undefined : "numeric",
    });
  }

  function appendLinkified(element, text) {
    const pattern = /https?:\/\/[^\s<]+/g;
    let lastIndex = 0;
    let match;

    while ((match = pattern.exec(text)) !== null) {
      let url = match[0];
      const trailing = url.match(/[.,;:!?)\]}'"]+$/);
      if (trailing) url = url.slice(0, -trailing[0].length);

      if (match.index > lastIndex) {
        element.append(document.createTextNode(text.slice(lastIndex, match.index)));
      }

      const link = document.createElement("a");
      link.href = url;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      link.textContent = url;
      element.append(link);

      lastIndex = match.index + url.length;
    }

    if (lastIndex < text.length) {
      element.append(document.createTextNode(text.slice(lastIndex)));
    }
  }

  function buildMessage(message, grouped, highlighted) {
    const row = document.createElement("article");
    row.className = "message";
    row.dataset.messageId = String(message.id);
    if (grouped) row.classList.add("grouped");
    if (highlighted) row.classList.add("is-new");

    const user = message.user || {
      id: message.userId,
      displayName: "Unknown",
      username: "unknown",
      avatarColor: "#8b5cf6",
    };

    if (state.user && user.id === state.user.id) {
      row.classList.add("is-mine");
    }

    const avatar = document.createElement("span");
    avatar.className = "avatar message-avatar";
    paintAvatar(avatar, user);

    const content = document.createElement("div");

    if (!grouped) {
      const head = document.createElement("div");
      head.className = "message-head";

      const name = document.createElement("span");
      name.className = "message-name";
      name.textContent = user.displayName;

      const time = document.createElement("time");
      time.className = "message-time";
      time.dateTime = new Date(message.createdAt).toISOString();
      time.textContent = formatTime(message.createdAt);

      head.append(name, time);

      if (state.user && user.id === state.user.id) {
        const tag = document.createElement("span");
        tag.className = "you-tag";
        tag.textContent = "you";
        head.append(tag);
      }

      content.append(head);
    }

    const body = document.createElement("p");
    body.className = "message-body";
    appendLinkified(body, message.body);
    content.append(body);

    row.append(avatar, content);
    return row;
  }

  function buildRoomIntro(room) {
    const intro = document.createElement("div");
    intro.className = "room-intro";

    const icon = document.createElement("div");
    icon.className = "room-intro-icon";
    icon.textContent = "#";

    const title = document.createElement("h3");
    title.textContent = `Welcome to #${room.slug}`;
    const description = document.createElement("p");
    description.textContent = room.description;
    const tag = document.createElement("span");
    tag.className = "intro-tag";
    tag.textContent = "This is the very beginning of the channel.";

    intro.append(icon, title, description, tag);
    return intro;
  }

  function renderMessages(highlightId = null) {
    const wasNearBottom = isNearBottom();
    const scrollTop = els.messages.scrollTop;
    els.messages.replaceChildren();

    if (state.loadingRoom) {
      const loading = document.createElement("div");
      loading.className = "messages-loading";
      for (let index = 0; index < 4; index += 1) {
        const bar = document.createElement("div");
        bar.className = "skeleton";
        loading.append(bar);
      }
      els.messages.append(loading);
      return;
    }

    if (!state.currentRoom) {
      const empty = document.createElement("div");
      empty.className = "messages-empty";
      empty.innerHTML = "<strong>No channel selected</strong><span>Pick a channel from the sidebar to start chatting.</span>";
      els.messages.append(empty);
      return;
    }

    const inner = document.createElement("div");
    inner.className = "messages-inner";
    inner.append(buildRoomIntro(state.currentRoom));

    if (state.messages.length === 0) {
      const empty = document.createElement("div");
      empty.className = "messages-empty";
      const strong = document.createElement("strong");
      strong.textContent = "No messages yet";
      const span = document.createElement("span");
      span.textContent = "Be the first to say something. No pressure.";
      empty.append(strong, span);
      inner.append(empty);
    } else {
      let previous = null;
      let currentDay = null;

      for (const message of state.messages) {
        const messageDay = dayKey(message.createdAt);
        if (messageDay !== currentDay) {
          const divider = document.createElement("div");
          divider.className = "date-divider";
          divider.textContent = dayLabel(message.createdAt);
          inner.append(divider);
          currentDay = messageDay;
          previous = null;
        }

        const grouped =
          previous !== null &&
          previous.userId === message.userId &&
          message.createdAt - previous.createdAt < 6 * 60 * 1000;

        inner.append(buildMessage(message, grouped, message.id === highlightId));
        previous = message;
      }
    }

    els.messages.append(inner);

    if (wasNearBottom) {
      scrollToBottom(highlightId === null ? "instant" : "smooth");
    } else {
      els.messages.scrollTop = scrollTop;
    }
  }

  function isNearBottom() {
    const element = els.messages;
    return element.scrollHeight - element.scrollTop - element.clientHeight < 130;
  }

  function scrollToBottom(behavior = "smooth") {
    window.requestAnimationFrame(() => {
      const top = els.messages.scrollHeight;
      if (behavior === "instant" || reduceMotion) {
        els.messages.scrollTop = top;
      } else {
        els.messages.scrollTo({ top, behavior: "smooth" });
      }
    });
  }

  /* ── Typing ────────────────────────────────────────────────────────── */

  function renderTyping() {
    els.typingBar.replaceChildren();
    if (state.typing.size === 0) return;

    const names = [...state.typing.values()].map(
      (entry) => entry.user.displayName.split(/\s+/)[0],
    );

    const dots = document.createElement("span");
    dots.className = "typing-dots";
    dots.innerHTML = "<i></i><i></i><i></i>";

    const label = document.createElement("span");
    if (names.length === 1) {
      label.textContent = `${names[0]} is typing`;
    } else if (names.length === 2) {
      label.textContent = `${names[0]} and ${names[1]} are typing`;
    } else {
      label.textContent = "Several people are typing";
    }

    els.typingBar.append(dots, label);
  }

  function scheduleTypingSweep() {
    if (state.typingTimer) window.clearTimeout(state.typingTimer);
    state.typingTimer = window.setTimeout(() => {
      const now = Date.now();
      let changed = false;
      for (const [userId, entry] of state.typing) {
        if (entry.expiresAt <= now) {
          state.typing.delete(userId);
          changed = true;
        }
      }
      if (changed) renderTyping();
      if (state.typing.size > 0) scheduleTypingSweep();
    }, 900);
  }

  function removeTyping(userId) {
    if (state.typing.delete(userId)) renderTyping();
  }

  function notifyTyping() {
    if (!state.ws || state.ws.readyState !== WebSocket.OPEN) return;
    if (!state.currentRoomId) return;
    const now = Date.now();
    if (now - state.lastTypingSent < 1800) return;
    state.lastTypingSent = now;
    state.ws.send(JSON.stringify({ type: "typing", roomId: state.currentRoomId }));
  }

  /* ── WebSocket ─────────────────────────────────────────────────────── */

  async function syncCurrentRoom() {
    if (!state.currentRoomId || state.loadingRoom) return;
    const roomId = state.currentRoomId;
    try {
      const data = await api(`/api/rooms/${roomId}/messages`);
      if (roomId !== state.currentRoomId || state.loadingRoom) return;
      state.messages = mergeMessages(data.messages, state.messages);
      if (data.room) state.currentRoom = data.room;
      renderHeader(state.currentRoom);
      renderMessages();
    } catch {
      // The next reconnect or room switch will try again.
    }
  }

  function setConnectionState(connection) {
    state.connection = connection;
    els.connectionPill.dataset.state = connection;
    els.connectionLabel.textContent =
      connection === "live" ? "Live" : connection === "connecting" ? "Connecting" : "Reconnecting";
  }

  function connectWebSocket() {
    if (state.loggedOut || !state.user) return;
    if (state.ws && (state.ws.readyState === WebSocket.OPEN || state.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }

    if (state.reconnectTimer) {
      window.clearTimeout(state.reconnectTimer);
      state.reconnectTimer = null;
    }

    setConnectionState("connecting");

    const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    let socket;
    try {
      socket = new WebSocket(`${protocol}//${window.location.host}/ws`);
    } catch {
      scheduleReconnect();
      return;
    }

    state.ws = socket;

    socket.addEventListener("open", () => {
      if (state.ws !== socket) return;
      const reconnected = state.hasConnected;
      state.hasConnected = true;
      state.reconnectAttempts = 0;
      setConnectionState("live");
      if (state.currentRoomId) {
        socket.send(JSON.stringify({ type: "join", roomId: state.currentRoomId }));
      }
      if (reconnected) syncCurrentRoom();
    });

    socket.addEventListener("message", (event) => {
      let payload;
      try {
        payload = JSON.parse(event.data);
      } catch {
        return;
      }
      handleSocketEvent(payload);
    });

    socket.addEventListener("close", () => {
      if (state.ws === socket) state.ws = null;
      if (state.loggedOut) return;
      setConnectionState("offline");
      scheduleReconnect();
    });

    socket.addEventListener("error", () => {
      socket.close();
    });
  }

  function scheduleReconnect() {
    if (state.loggedOut || !state.user) return;
    if (state.reconnectTimer) window.clearTimeout(state.reconnectTimer);

    state.reconnectAttempts += 1;
    const delay = Math.min(1000 * 2 ** Math.min(state.reconnectAttempts - 1, 4), 15000);
    state.reconnectTimer = window.setTimeout(() => {
      state.reconnectTimer = null;
      connectWebSocket();
    }, delay);
  }

  function handleSocketEvent(event) {
    switch (event.type) {
      case "hello":
        if (event.user) {
          state.user = event.user;
          renderMe();
        }
        setOnline(event.online);
        break;

      case "presence":
        setOnline(event.online);
        break;

      case "joined":
        break;

      case "message": {
        const message = event.message;
        if (!message) return;

        if (message.roomId === state.currentRoomId) {
          if (state.messages.some((item) => item.id === message.id)) return;
          state.messages.push(message);
          removeTyping(message.userId);
          const stick = isNearBottom();
          renderMessages(message.id);
          if (stick || (state.user && message.userId === state.user.id)) {
            scrollToBottom("smooth");
          }
        } else {
          state.unread.set(message.roomId, (state.unread.get(message.roomId) || 0) + 1);
          renderRooms();
        }
        break;
      }

      case "typing":
        if (
          event.user &&
          event.roomId === state.currentRoomId &&
          state.user &&
          event.user.id !== state.user.id
        ) {
          state.typing.set(event.user.id, {
            user: event.user,
            expiresAt: Date.now() + 4200,
          });
          renderTyping();
          scheduleTypingSweep();
        }
        break;

      case "error":
        if (event.text) toast(event.text);
        break;

      default:
        break;
    }
  }

  /* ── Composer ──────────────────────────────────────────────────────── */

  function autoGrow() {
    const input = els.messageInput;
    input.style.height = "auto";
    input.style.height = `${Math.min(input.scrollHeight, 140)}px`;
  }

  function updateSendButton() {
    els.sendButton.disabled = els.messageInput.value.trim().length === 0 || !state.currentRoomId;
  }

  function onComposerInput() {
    autoGrow();
    updateSendButton();
    if (els.messageInput.value.trim()) notifyTyping();
  }

  function onComposerKeyDown(event) {
    if (event.key !== "Enter" || event.shiftKey || event.isComposing || event.keyCode === 229) {
      return;
    }
    event.preventDefault();
    els.composer.requestSubmit();
  }

  function onSend(event) {
    event.preventDefault();
    const body = els.messageInput.value.trim();
    if (!body || !state.currentRoomId) return;

    if (!state.ws || state.ws.readyState !== WebSocket.OPEN) {
      if (state.loggedOut) return;
      toast("Still reconnecting — give it a second and try again.");
      connectWebSocket();
      return;
    }
    if (new TextEncoder().encode(body).length > 8000) {
      toast("That message is a little too long.");
      return;
    }

    state.ws.send(
      JSON.stringify({
        type: "message",
        roomId: state.currentRoomId,
        body,
      }),
    );

    els.messageInput.value = "";
    autoGrow();
    updateSendButton();
    els.messageInput.focus({ preventScroll: true });
  }

  function insertEmoji(emoji) {
    const input = els.messageInput;
    const start = input.selectionStart ?? input.value.length;
    const end = input.selectionEnd ?? input.value.length;
    input.setRangeText(emoji, start, end, "end");
    input.focus({ preventScroll: true });
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }

  function toggleEmoji() {
    state.emojiOpen = !state.emojiOpen;
    els.emojiPicker.hidden = !state.emojiOpen;
    els.emojiButton.setAttribute("aria-expanded", String(state.emojiOpen));
    if (state.emojiOpen) closeDrawers();
  }

  function closeEmoji() {
    state.emojiOpen = false;
    els.emojiPicker.hidden = true;
    els.emojiButton.setAttribute("aria-expanded", "false");
  }

  function renderEmojiPicker() {
    const fragment = document.createDocumentFragment();
    for (const emoji of EMOJIS) {
      const button = document.createElement("button");
      button.type = "button";
      button.dataset.emoji = emoji;
      button.textContent = emoji;
      fragment.append(button);
    }
    els.emojiPicker.append(fragment);
  }

  /* ── Drawers ───────────────────────────────────────────────────────── */

  function openDrawer(which) {
    closeEmoji();
    closeDrawers();
    els.drawerScrim.hidden = false;
    if (which === "sidebar") {
      els.sidebar.classList.add("is-open");
    } else {
      els.membersPanel.classList.add("is-open");
    }
  }

  function closeDrawers() {
    els.sidebar.classList.remove("is-open");
    els.membersPanel.classList.remove("is-open");
    els.drawerScrim.hidden = true;
  }

  /* ── Toast ─────────────────────────────────────────────────────────── */

  function toast(message, duration = 3400) {
    window.clearTimeout(state.toastTimer);
    els.toast.textContent = message;
    els.toast.hidden = false;
    window.requestAnimationFrame(() => els.toast.classList.add("is-visible"));

    state.toastTimer = window.setTimeout(() => {
      els.toast.classList.remove("is-visible");
      window.setTimeout(() => {
        els.toast.hidden = true;
      }, 220);
    }, duration);
  }

  /* ── Event wiring ──────────────────────────────────────────────────── */

  function wireEvents() {
    els.tabLogin.addEventListener("click", () => setAuthMode("login"));
    els.tabRegister.addEventListener("click", () => setAuthMode("register"));

    els.authFootnote.addEventListener("click", (event) => {
      const link = event.target.closest("#switch-link");
      if (!link) return;
      setAuthMode(state.authMode === "login" ? "register" : "login");
    });

    els.authForm.addEventListener("submit", onAuthSubmit);

    els.togglePassword.addEventListener("click", () => {
      const reveal = els.password.type === "password";
      els.password.type = reveal ? "text" : "password";
      els.togglePassword.classList.toggle("is-visible", reveal);
      els.togglePassword.setAttribute("aria-label", reveal ? "Hide password" : "Show password");
      els.password.focus({ preventScroll: true });
    });

    els.logoutButton.addEventListener("click", logout);

    els.menuButton.addEventListener("click", () => openDrawer("sidebar"));
    els.membersButton.addEventListener("click", () => openDrawer("members"));
    els.sidebarClose.addEventListener("click", closeDrawers);
    els.membersClose.addEventListener("click", closeDrawers);
    els.drawerScrim.addEventListener("click", closeDrawers);

    els.roomList.addEventListener("click", (event) => {
      const button = event.target.closest(".room-button");
      if (!button) return;
      selectRoom(Number(button.dataset.roomId));
    });

    els.composer.addEventListener("submit", onSend);
    els.messageInput.addEventListener("input", onComposerInput);
    els.messageInput.addEventListener("keydown", onComposerKeyDown);

    els.emojiButton.addEventListener("click", toggleEmoji);
    els.emojiPicker.addEventListener("click", (event) => {
      const button = event.target.closest("button[data-emoji]");
      if (!button) return;
      insertEmoji(button.dataset.emoji);
      closeEmoji();
    });

    document.addEventListener("click", (event) => {
      if (
        state.emojiOpen &&
        !els.emojiPicker.contains(event.target) &&
        !els.emojiButton.contains(event.target)
      ) {
        closeEmoji();
      }
    });

    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape") {
        closeDrawers();
        closeEmoji();
      }
    });

    window.addEventListener("online", () => {
      if (state.user && !state.loggedOut) connectWebSocket();
    });

    window.addEventListener("resize", () => {
      if (window.innerWidth > 1120) {
        els.membersPanel.classList.remove("is-open");
      }
      if (window.innerWidth > 960) {
        els.sidebar.classList.remove("is-open");
      }
      if (window.innerWidth > 960 && window.innerWidth > 1120) {
        els.drawerScrim.hidden = true;
      }
    });

    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && state.user && !state.loggedOut) {
        connectWebSocket();
      }
    });
  }

  /* ── Boot ──────────────────────────────────────────────────────────── */

  async function boot() {
    renderEmojiPicker();
    wireEvents();
    autoGrow();
    updateSendButton();

    try {
      const { user } = await api("/api/me");
      await enterApp(user);
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) {
        showAuth();
      } else {
        showAuth("Could not reach the server. Is it running?");
      }
    }
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
