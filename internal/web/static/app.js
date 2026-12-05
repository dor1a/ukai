// Clear the URL field after a download was queued. The server marks a
// rejected submission with an X-Ukai-Error header, and then the field keeps
// what was typed.
document.addEventListener("htmx:afterRequest", function (event) {
  var form = event.target;
  if (!form.matches || !form.matches("form.submit")) {
    return;
  }
  var xhr = event.detail.xhr;
  if (event.detail.successful && xhr && !xhr.getResponseHeader("X-Ukai-Error")) {
    form.reset();
    // After a partly queued batch the box was swapped in holding the URLs
    // left, which reset() would bring back, so empty it outright.
    var box = form.querySelector("textarea");
    if (box) {
      box.value = "";
      box.defaultValue = "";
    }
  }
});

// Enter in the URL box queues the download, as the single-line field did.
// Shift+Enter starts a new line for another URL.
document.addEventListener("keydown", function (event) {
  var box = event.target;
  if (event.key !== "Enter" || event.shiftKey || event.isComposing || !box.matches || !box.matches("form.submit textarea")) {
    return;
  }
  event.preventDefault();
  box.form.requestSubmit();
});

// Keep the job list's own refresh from replacing it while something in it is
// playing: the swap would move the player and could stop it. The refresh is
// skipped before it is sent, and also when playback started while it was on
// its way. The next tick tries again. A button or page link answered into the
// list still swaps. Where the browser has moveBefore, htmx moves a preserved
// player without stopping it, so the list refreshes as usual there, unless
// the new list no longer has the player: its download moved to another page.
var movesPlayers = typeof Element !== "undefined" && typeof Element.prototype.moveBefore === "function";

// The players playing in a list, by their ids.
function playing(list) {
  var ids = [];
  var media = list.querySelectorAll("audio, video");
  for (var i = 0; i < media.length; i++) {
    if (!media[i].paused) {
      var player = media[i].closest(".player");
      ids.push(player ? player.id : "");
    }
  }
  return ids;
}

function ownList(list) {
  return list && (list.id === "jobs" || list.id === "subs");
}

// The list's own refreshes, by their request.
var ownRefreshes = new WeakSet();

document.addEventListener("htmx:beforeRequest", function (event) {
  var list = event.detail.elt;
  if (!ownList(list)) {
    return;
  }
  if (!movesPlayers && playing(list).length) {
    event.preventDefault();
  } else if (event.detail.xhr) {
    ownRefreshes.add(event.detail.xhr);
  }
});

document.addEventListener("htmx:beforeSwap", function (event) {
  var list = event.detail.elt;
  if (!ownList(list) || !ownRefreshes.has(event.detail.xhr)) {
    return;
  }
  var ids = playing(list);
  var html = String(event.detail.serverResponse || "");
  var lost = ids.some(function (id) {
    return !id || html.indexOf('id="' + id + '"') < 0;
  });
  if (ids.length && (!movesPlayers || lost)) {
    event.detail.shouldSwap = false;
  }
});

// A subscription's download list stays open or folded as its viewer left it
// across the list's refreshes. Until the viewer toggles it, it follows the
// page, which opens it while one of its downloads is queued or running.
// Only a click on its summary counts: a refresh that brings in an open list
// fires a toggle event too. The state goes back on at htmx:afterSwap, which
// htmx fires in the same task that inserts the new list. htmx:afterSettle
// comes 20ms later, after the browser has painted the list open, so a folded
// list flashed open on every refresh.
var subJobsOpen = {};

document.addEventListener("click", function (event) {
  var summary = event.target.closest && event.target.closest("details.sub-jobs[data-sub] > summary");
  if (summary) {
    // The click comes before the browser opens or folds the list.
    var list = summary.parentElement;
    subJobsOpen[list.getAttribute("data-sub")] = !list.open;
  }
}, true);

document.addEventListener("htmx:afterSwap", function () {
  var lists = document.querySelectorAll("details.sub-jobs[data-sub]");
  for (var i = 0; i < lists.length; i++) {
    var id = lists[i].getAttribute("data-sub");
    if (Object.prototype.hasOwnProperty.call(subJobsOpen, id) && lists[i].open !== subJobsOpen[id]) {
      lists[i].open = subJobsOpen[id];
    }
  }
});

// The play button opens the player under its row and starts it; pressing it
// again hides and pauses it. The player keeps its state across refreshes
// (hx-preserve), so the button is set to match after each swap.
document.addEventListener("click", function (event) {
  var button = event.target.closest && event.target.closest("[data-play]");
  if (!button) {
    return;
  }
  var player = document.getElementById(button.getAttribute("data-play"));
  if (!player) {
    return;
  }
  var media = player.querySelector("audio, video");
  player.hidden = !player.hidden;
  button.setAttribute("aria-expanded", player.hidden ? "false" : "true");
  if (media) {
    if (player.hidden) {
      media.pause();
    } else {
      var started = media.play();
      if (started && started.catch) {
        started.catch(function () {});
      }
    }
  }
});

document.addEventListener("htmx:afterSettle", function () {
  var buttons = document.querySelectorAll("[data-play]");
  for (var i = 0; i < buttons.length; i++) {
    var player = document.getElementById(buttons[i].getAttribute("data-play"));
    buttons[i].setAttribute("aria-expanded", player && !player.hidden ? "true" : "false");
  }
});

// A menu closes when something outside it is clicked.
document.addEventListener("click", function (event) {
  var open = document.querySelectorAll("details.more[open]");
  for (var i = 0; i < open.length; i++) {
    if (!open[i].contains(event.target)) {
      open[i].open = false;
    }
  }
});

// After a subscription was added, fold the form away again.
document.addEventListener("htmx:afterRequest", function (event) {
  var form = event.target;
  if (!form.matches || !form.matches("form.add-sub-form")) {
    return;
  }
  var xhr = event.detail.xhr;
  if (event.detail.successful && xhr && !xhr.getResponseHeader("X-Ukai-Error")) {
    form.reset();
    var details = form.closest("details");
    if (details) {
      details.open = false;
    }
  }
});

// Removing a download or clearing the list asks first, in a dialog that
// deletes the downloaded files unless "Keep the files" is checked. The forms
// post files=1 only through it, so a form sent without scripts keeps them.
// The dialog sits outside the job list, which refreshes while anything runs,
// so it remembers the form and finds it again by its address on confirm. A
// refresh may have moved it off the list (to another page of a subscription's
// downloads): then the form it asked about goes as it was, with the pages
// the list shows now. It also remembers whether it offered to delete files
// and, for Clear finished, when the last listed job had finished: a refresh
// may bring jobs and files the dialog never asked about, and those stay.
var removing = null;
var removingFiles = false;
var removingUpto = null;

document.addEventListener("submit", function (event) {
  var form = event.target;
  if (!form.matches || !form.matches("form[data-remove]")) {
    return;
  }
  if (form.getAttribute("data-confirmed") === "1") {
    form.removeAttribute("data-confirmed");
    return;
  }
  var dialog = document.getElementById("remove-dialog");
  if (!dialog || !dialog.showModal) {
    return;
  }
  event.preventDefault();
  event.stopPropagation();
  var files = parseInt(form.getAttribute("data-files"), 10) > 0;
  removing = form;
  removingFiles = files;
  var upto = form.querySelector("input[name=upto]");
  removingUpto = upto ? upto.value : null;
  dialog.querySelector("h2").textContent = form.getAttribute("data-heading");
  dialog.querySelector(".what").textContent = form.getAttribute("data-what");
  dialog.querySelector(".files").hidden = !files;
  dialog.querySelector("input[name=keep]").checked = false;
  dialog.querySelector("button[value=confirm]").textContent = form.getAttribute("data-action");
  dialog.returnValue = "";
  dialog.showModal();
}, true);

document.addEventListener("close", function (event) {
  var dialog = event.target;
  if (dialog.id !== "remove-dialog") {
    return;
  }
  var asked = removing;
  var offered = removingFiles;
  var shownUpto = removingUpto;
  removing = null;
  removingFiles = false;
  removingUpto = null;
  if (dialog.returnValue !== "confirm" || !asked) {
    return;
  }
  var action = asked.getAttribute("action");
  var files = offered && !dialog.querySelector("input[name=keep]").checked ? "1" : "";
  var forms = document.querySelectorAll("form[data-remove]");
  for (var i = 0; i < forms.length; i++) {
    if (forms[i].getAttribute("action") === action) {
      forms[i].querySelector("input[name=files]").value = files;
      var upto = forms[i].querySelector("input[name=upto]");
      if (upto && shownUpto !== null) {
        upto.value = shownUpto;
      }
      forms[i].setAttribute("data-confirmed", "1");
      forms[i].requestSubmit();
      return;
    }
  }
  if (typeof htmx === "undefined") {
    return;
  }
  var values = {};
  new FormData(asked).forEach(function (value, name) {
    if (name.indexOf("p.") !== 0) {
      values[name] = value;
    }
  });
  var pages = document.querySelectorAll("#sub-pages input");
  for (var j = 0; j < pages.length; j++) {
    values[pages[j].name] = pages[j].value;
  }
  values.files = files;
  if (shownUpto !== null) {
    values.upto = shownUpto;
  }
  // A refresh on its way would draw the list from before the removal over
  // its answer: the form's own hx-sync stops it, and this request has none.
  var list = document.querySelector(asked.getAttribute("hx-target"));
  if (list) {
    htmx.trigger(list, "htmx:abort");
  }
  htmx.ajax("POST", action, {target: asked.getAttribute("hx-target"), swap: "outerHTML", values: values});
}, true);

