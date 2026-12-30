'use strict';

// A string leaf is a URL, an array holds selectors whose first match is
// clicked, a function runs, an object is a sub-chord.
var chordMap = {
  g: {
    g: '/',
    i: '/?q=inbox:true',
    c: {
      a: '/categories',
      o: '/collections',
    },
    t: '/tags',
    r: '/relations',
    s: '/settings',
  },
  t: {
    r: ['#btn-detail-rename'],
    n: ['#btn-detail-note'],
    c: ['#tag-batch-bar:not([hidden]) #btn-batch-category', '#btn-detail-category'],
    a: ['#tag-batch-bar:not([hidden]) #btn-batch-alias', '#btn-detail-alias'],
    m: ['#tag-batch-bar:not([hidden]) #btn-batch-merge'],
    i: ['#tag-batch-bar:not([hidden]) #btn-batch-imply'],
    f: ['#tag-batch-bar:not([hidden]) #btn-batch-merge-folded'],
    d: ['#tag-batch-bar:not([hidden]) #btn-batch-distinct', '#tag-batch-bar:not([hidden]) #btn-batch-undistinct'],
  },
  // Empty on purpose: its leaves are the digits, one per plugin button that
  // can be reached.
  x: {},
  e: {
    c: ['.btn-add-collection'],
    n: ['.btn-edit-note'],
    r: ['[data-relations-add]'],
    t: ['#remove-tags-btn'],
    g: ['#transfer-image-btn'],
  },
};

var digitHooks = [];

function chordDigitTargets(node) {
  if (node === chordMap.e) return document.querySelectorAll('.btn-edit-collection');
  for (var i = 0; i < digitHooks.length; i++) {
    var own = digitHooks[i](node);
    if (own) return own;
  }
  if (node === chordMap.x) return document.querySelectorAll('.plugin-btn:not(:disabled, dialog *, details:not([open]) *, #plugin-batch-bar:not(.visible) *)');
  return null;
}

// Each button x reaches shows its digit until the chord ends.
function markChordDigits() {
  var hint = document.querySelector('.chord-leader-hint');
  var marked = Array.from(chordDigitTargets(chordMap.x)).slice(0, 9);
  marked.forEach(function(b, i) { b.dataset.chordDigit = i + 1; });
  var ended = new MutationObserver(function() {
    if (hint.isConnected) return;
    ended.disconnect();
    marked.forEach(function(b) { delete b.dataset.chordDigit; });
  });
  ended.observe(document.body, {childList: true, subtree: true});
}

// body is overflow:hidden and #content scrolls instead, so the window
// usually does not.
function pageScroller(el) {
  var node = el && el.parentElement;
  while (node) {
    var ov = getComputedStyle(node).overflowY;
    if ((ov === 'auto' || ov === 'scroll') && node.scrollHeight > node.clientHeight) {
      return node;
    }
    node = node.parentElement;
  }
  return document.scrollingElement || document.documentElement;
}

function scrollPageTo(el, top) {
  var s = pageScroller(el);
  if (s === document.documentElement || s === document.body || s === document.scrollingElement) {
    window.scrollTo({ top: top });
  } else {
    s.scrollTo({ top: top });
  }
}

function scrollToTop(el) { scrollPageTo(el, 0); }
function scrollToBottom(el) {
  var s = pageScroller(el);
  scrollPageTo(el, s.scrollHeight);
}

function setFocused(items, idx, block) {
  items.forEach(function(el) { el.classList.remove('focused'); });
  items[idx].classList.add('focused');
  items[idx].scrollIntoView({ block: block || 'nearest' });
}

function moveGridCursor(dx, dy, cells) {
  var cards = cells || Array.from(document.querySelectorAll('.thumb-card'));
  if (cards.length === 0) return false;
  var idx = cards.findIndex(function(c) { return c.classList.contains('focused'); });
  if (idx < 0) {
    idx = 0;
  } else if (dy !== 0) {
    // By position: the inbox's cluster headers take full rows and leave
    // short ones, so the index step drifts across columns.
    var from = cards[idx];
    var rowTop = null;
    cards.forEach(function(c) {
      var d = (c.offsetTop - from.offsetTop) * dy;
      if (d > 0 && (rowTop === null || d < (rowTop - from.offsetTop) * dy)) rowTop = c.offsetTop;
    });
    if (rowTop === null) {
      if (dy < 0) scrollToTop(from); else scrollToBottom(from);
      return true;
    }
    var best = -1;
    cards.forEach(function(c, i) {
      if (c.offsetTop !== rowTop) return;
      if (best < 0 || Math.abs(c.offsetLeft - from.offsetLeft) < Math.abs(cards[best].offsetLeft - from.offsetLeft)) best = i;
    });
    idx = best;
  } else {
    idx = Math.max(0, Math.min(cards.length - 1, idx + dx));
  }
  setFocused(cards, idx);
  return true;
}

function moveTagRowCursor(step) {
  var rows = Array.from(document.querySelectorAll('.tag-row'));
  if (rows.length === 0) return false;
  var focused = document.querySelector('.tag-row.focused');
  var at = focused ? rows.indexOf(focused) + step : 0;
  setFocused(rows, Math.max(0, Math.min(rows.length - 1, at)));
  return true;
}

function jumpGridCursor(target, cells) {
  var cards = cells || Array.from(document.querySelectorAll('.thumb-card'));
  if (cards.length === 0) return false;
  setFocused(cards, target === 'first' ? 0 : cards.length - 1);
  return true;
}

function stepThumbSize(delta) {
  var btns = Array.from(document.querySelectorAll('#thumb-size-ramp button'));
  if (btns.length === 0) return false;
  var at = btns.findIndex(function(b) { return b.getAttribute('aria-pressed') === 'true'; });
  var next = Math.max(0, Math.min(btns.length - 1, (at < 0 ? 0 : at) + delta));
  if (next !== at) btns[next].click();
  return true;
}

function clickPagination(needle) {
  var links = document.querySelectorAll('.pagination a');
  for (var i = 0; i < links.length; i++) {
    if (links[i].textContent.indexOf(needle) >= 0) { links[i].click(); return true; }
  }
  return false;
}

function handlePaginationKey(e) {
  if (e.key === '[') return clickPagination('Prev');
  if (e.key === ']') return clickPagination('Next');
  if (e.key === 'G') return clickPagination('Last');
  if (e.key === 'p') {
    var jp = document.querySelector('.page-jump');
    if (jp) { jp.click(); return true; }
  }
  return false;
}

// A data-ref page was opened from another image's similar list, so back
// unwinds that chain one step at a time.
function detailRefBack() {
  var detailPage = document.getElementById('detail-page');
  if (detailPage && detailPage.dataset.ref && history.length > 1) { history.back(); return true; }
  return false;
}

function detailBack() {
  if (detailRefBack()) return;
  var backLink = document.querySelector('.back-link');
  if (backLink) backLink.click();
  else window.location.href = '/';
}

function navDetailArrow(direction, noun) {
  var word = direction === 'prev' ? 'Previous' : 'Next';
  var a = document.querySelector('.nav-arrow[title^="' + word + ' ' + noun + '"]');
  if (a && a.href) { window.location.href = a.href; return true; }
  return false;
}

// A pinch-zoomed page is left alone, since there the finger pans.
function onSwipe(el, prev, next) {
  var x0 = null, y0 = 0, t0 = 0;
  el.addEventListener('pointerdown', function (e) {
    if (e.pointerType === 'touch' && !e.isPrimary) x0 = null;
    if (e.pointerType !== 'touch' || !e.isPrimary || e.target.closest('video[controls]')) return;
    x0 = e.clientX; y0 = e.clientY; t0 = e.timeStamp;
  });
  el.addEventListener('pointercancel', function () { x0 = null; });
  el.addEventListener('pointerup', function (e) {
    if (x0 === null || !e.isPrimary) return;
    var dx = e.clientX - x0, dy = e.clientY - y0;
    x0 = null;
    if (e.timeStamp - t0 > 600 || Math.abs(dx) < 50 || Math.abs(dx) < 2 * Math.abs(dy)) return;
    if (window.visualViewport && window.visualViewport.scale > 1.01) return;
    if (dx > 0) prev(); else next();
  });
}

document.addEventListener('DOMContentLoaded', function () {
  var media = document.querySelector('.detail-media');
  if (media) onSwipe(media, function () { navDetailArrow('prev', 'image'); }, function () { navDetailArrow('next', 'image'); });
});

// The tag page and the tags listing both host the editor as
// #implications-editor, carrying its tag's id.
function handleImplicationAdded(event) {
  var hdr = event.detail.xhr.getResponseHeader('HX-Trigger') || '';
  if (hdr.indexOf('implication-added') === -1) return;
  var input = document.getElementById('implication-add-input');
  if (input) input.value = '';
  clearSlots('implication-add-suggest');
  var editor = document.getElementById('implications-editor');
  htmx.ajax('GET', '/tags/' + editor.dataset.tagId + '/implications', {target: '#implications-editor', swap: 'innerHTML'});
}

function pruneRelationRow(btn) {
  var li = btn.closest('li');
  if (!li) return;
  var ul = li.parentElement;
  li.remove();
  if (ul && ul.classList.contains('tag-list') && !ul.querySelector('li')) {
    var sub = ul.previousElementSibling;
    if (sub && sub.classList.contains('relation-origin-sub')) sub.remove();
    ul.remove();
  }
}

function pruneRelationGroup(btn) {
  var sub = btn.closest('.relation-origin-sub');
  if (!sub) return;
  var ul = sub.nextElementSibling;
  if (ul && ul.classList.contains('tag-list')) ul.remove();
  sub.remove();
}

var SORT_TERM = /^(sort:|order:((newest|filesize|order|random|similarity|id)([:_](asc|desc))?$|data:))/i;

// The usual sort is left out, but a similar: or collection: search has one
// of its own, so there every pick is written.
function writeSortTerm(sort, order) {
  var si = document.getElementById('search-input');
  if (!si) return;
  var terms = queryTerms(si.value);
  var kept = terms.filter(function(t) { return !SORT_TERM.test(t); });
  if (kept.length !== terms.length) kept = tidyQueryTerms(kept);
  var usual = sort === 'order' ? 'asc' : 'desc';
  if (sort === 'random') order = usual;
  if (sort !== 'newest' || order !== usual || kept.some(function(t) { return /^(similar|collection):/i.test(t); })) {
    kept.push('sort:' + sort + (order === usual ? '' : ':' + order));
  }
  si.value = kept.join(' ');
}

// Collection order forces asc: a descending pick carried over would
// render the collection backwards.
function applySortChange(changed) {
  var sortEl = document.getElementById('search-sort');
  var orderEl = document.getElementById('search-order');
  if (!sortEl || !orderEl) return false;
  if (changed === sortEl && sortEl.value === 'order') orderEl.value = 'asc';
  writeSortTerm(sortEl.value, orderEl.value);
  // A seed belongs to the random sort; left on the form it rides into the
  // pushed URL and into Save search.
  if (sortEl.value !== 'random') {
    var seedEl = document.querySelector('#search-form input[name="seed"]');
    if (seedEl) seedEl.remove();
  }
  return submitSearch();
}

function cycleSort() {
  var sortEl = document.getElementById('search-sort');
  if (!sortEl) return false;
  var order = ['newest', 'filesize', 'order', 'random'];
  var i = order.indexOf(sortEl.value);
  var next = order[(i + 1) % order.length];
  if (next === 'random') {
    applyRandomSort();
    return true;
  }
  sortEl.value = next;
  return applySortChange(sortEl);
}

function flipSortDirection() {
  var orderEl = document.getElementById('search-order');
  if (!orderEl) return false;
  orderEl.value = orderEl.value === 'asc' ? 'desc' : 'asc';
  return applySortChange(orderEl);
}

// Dispatch, not form.submit(): htmx listens for the submit event, which
// submit() never fires.
function submitSearch() {
  var form = document.getElementById('search-form');
  if (!form) return false;
  form.dispatchEvent(new Event('submit', { bubbles: true }));
  return true;
}

function focusFirstSelector(selectors) {
  for (var i = 0; i < selectors.length; i++) {
    var el = document.querySelector(selectors[i]);
    if (el) { revealSidebarFor(el); el.focus(); if (el.select) el.select(); return true; }
  }
  return false;
}

function isGalleryPage()    { return !!document.querySelector('.thumb-grid, #gallery-grid'); }
function isDetailPage()     { return !!document.getElementById('detail-page'); }
function isTagDetailPage()  { return !!document.getElementById('tag-detail-page'); }
function isTagsPage()       { return !!document.getElementById('tags-page'); }
function isCategoriesPage() { return !!document.getElementById('categories-page'); }
function batchBarVisible()  { return !!document.querySelector('#batch-bar.visible'); }

var surfaceHooks = [];

function activeSurfaces() {
  var s = ['anywhere'];
  if (isGalleryPage())    s.push('gallery');
  if (selectionArmed())   s.push('selection');
  if (isDetailPage())     s.push('detail');
  if (isTagsPage())       s.push('tags');
  if (isTagDetailPage())  s.push('tag-detail');
  if (isCategoriesPage()) s.push('categories');
  if (isSettingsPage())   s.push('settings');
  if (document.getElementById('relations-session-page')) s.push('relations');
  surfaceHooks.forEach(function(fn) { var name = fn(); if (name) s.push(name); });
  return s;
}

var keyHooks = {first: [], keys: [], space: []};
var backPageIds = [];

function keyHook(where, e) {
  return keyHooks[where].some(function(fn) { return fn(e); });
}

function isBackPage() {
  return isDetailPage() || backPageIds.some(function(id) { return document.getElementById(id); });
}

document.addEventListener('keydown', function(e) {
  var tag = e.target.tagName.toLowerCase();
  var isInput = tag === 'input' || tag === 'textarea' || tag === 'select' || e.target.isContentEditable;

  if (!isInput && !chorded(e) && chordStep(e)) return;
  if (keyHook('first', e)) return;

  if (e.key === 'Escape') {
    if (isInput) { e.target.blur(); return; }
    if (document.querySelector('dialog[open]')) return;
    if (selectionArmed()) {
      e.preventDefault();
      selectMode = false;
      clearSelection();
      return;
    }
    if (document.body.classList.contains('tag-focus') || focusedTagRow()) {
      e.preventDefault();
      exitTagFocusMode();
      return;
    }
    if (isBackPage()) {
      e.preventDefault();
      detailBack();
      return;
    }
    // A page handler may already have used this Esc, e.g. to close the
    // compare slider.
    if (e.defaultPrevented) return;
    var escBackEl = document.querySelector('[data-esc-back]');
    if (escBackEl) {
      var dest = escBackEl.dataset.escBack;
      if (dest) {
        e.preventDefault();
        window.location.href = dest;
        return;
      }
    }
    return;
  }

  if (!isInput && keyInDialog(e)) return;

  if (isInput) return;

  if ((e.ctrlKey || e.metaKey) && (e.key === 'a' || e.key === 'A')) {
    if (document.querySelector('.thumb-checkbox')) {
      e.preventDefault();
      selectAll();
      return;
    }
    var tagPageBox = document.getElementById('tag-select-page');
    if (tagPageBox) {
      e.preventDefault();
      if (!tagPageBox.checked) tagPageBox.click();
    }
    return;
  }

  if (chorded(e)) return;

  if (e.key === '?') {
    toggleShortcutSheet(e);
    return;
  }

  if (e.key === 's' || e.key === '/') {
    if (focusFirstSelector(['#search-input', '#sidebar-inner input[name="q"]'])) {
      e.preventDefault();
      return;
    }
  }

  // Clicks the toggle even where CSS hides it: its handler picks the job
  // by viewport width.
  if (e.key === 'b') {
    if (clickFirstSelector(['#sidebar-toggle'])) { e.preventDefault(); return; }
  }

  if (e.key === 'Y') {
    var syncForm = document.querySelector('form[hx-post="/internal/sync"]');
    if (syncForm) { e.preventDefault(); syncForm.requestSubmit ? syncForm.requestSubmit() : syncForm.submit(); return; }
  }

  if (e.key === '\\') {
    var swDlg = document.getElementById('gallery-switch-dialog');
    if (swDlg) { e.preventDefault(); swDlg.showModal(); return; }
  }

  if (e.key === 'g') {
    e.preventDefault();
    enterChord(chordMap.g, 'g');
    return;
  }

  if (e.key === 'e' && isDetailPage()) {
    e.preventDefault();
    enterChord(chordMap.e, 'e');
    return;
  }

  if (e.key === 'x') {
    if (chordDigitTargets(chordMap.x).length) {
      e.preventDefault();
      enterChord(chordMap.x, 'x');
      markChordDigits();
      return;
    }
  }

  if (e.key === 't' && (isTagsPage() || isTagDetailPage())) {
    e.preventDefault();
    enterChord(chordMap.t, 't');
    return;
  }

  if (isTagsPage()) {
    if (e.key === 'n') {
      if (clickFirstSelector(['#btn-create-tag'])) { e.preventDefault(); return; }
    }
    if (e.key === 'N') {
      if (clickFirstSelector(['#btn-create-alias'])) { e.preventDefault(); return; }
    }
  }

  if (handlePaginationKey(e)) { e.preventDefault(); return; }

  if (isCategoriesPage() && e.key === 'n') {
    if (focusFirstSelector(['.add-cat-form input[name="name"]'])) { e.preventDefault(); return; }
  }

  if (settingsSectionKey(e)) return;

  if (keyHook('keys', e)) return;

  if (e.key === 'f') {
    if (batchBarVisible()) { e.preventDefault(); openBatchDialog('batch-fav', 'selection'); return; }
    if (clickFirstSelector(['.btn-fav'])) { e.preventDefault(); return; }
  }

  if (e.key === 'a') {
    if (batchBarVisible()) { e.preventDefault(); openTagDialog('selection'); return; }
    var tagInput = document.getElementById('tag-input');
    if (tagInput) { e.preventDefault(); tagInput.focus(); return; }
  }

  if (e.key === 'r') {
    if (batchBarVisible()) { e.preventDefault(); openStripDialog('selection'); return; }
    if (isDetailPage()) { e.preventDefault(); enterTagFocusMode(); return; }
  }

  if ((e.key === '[' || e.key === ']') && isDetailPage()) {
    var step = document.querySelector('.coll-nav-keyed .coll-step[data-dir="' + (e.key === '[' ? 'prev' : 'next') + '"]');
    if (step) { e.preventDefault(); window.location.href = step.href; return; }
  }

  if (e.key === 'd' && isDetailPage()) {
    if (clickFirstSelector(['.detail-actions a[download]'])) { e.preventDefault(); return; }
  }

  if (e.key === 'B' && isDetailPage()) {
    var modeBtn = document.querySelector('.tag-mode-toggle');
    if (modeBtn) { e.preventDefault(); revealSidebarFor(modeBtn); modeBtn.click(); return; }
  }

  if (e.key === 'm') {
    if (batchBarVisible()) { e.preventDefault(); openBatchPlaceDialog('selection'); return; }
    if (isDetailPage() && document.getElementById('place-image-dialog')) {
      e.preventDefault(); openPlaceImageDialog(); return;
    }
  }

  if (e.key === 'i') {
    if (batchBarVisible()) { e.preventDefault(); openBatchDialog('batch-inbox', 'selection'); return; }
    if (isDetailPage()) {
      if (clickFirstSelector(['.btn-inbox'])) { e.preventDefault(); return; }
    }
  }

  if (e.key === 'c' && batchBarVisible()) { e.preventDefault(); openBatchCollectionDialog('selection'); return; }

  if (e.key === 'd' && batchBarVisible()) { e.preventDefault(); openBatchDownloadDialog('selection'); return; }

  if (e.key === 'T' && batchBarVisible()) {
    if (clickFirstSelector(['#batch-bar.visible #batch-transfer'])) { e.preventDefault(); return; }
  }

  // Not gated on a selection: invert and select-all-matching are used
  // with nothing picked yet.
  if (e.key === 'I' && selectionArmed()) {
    if (clickFirstSelector(['#batch-invert'])) { e.preventDefault(); return; }
  }

  if (e.key === 'A') {
    if (clickFirstSelector(['#batch-select-all-matching:not([hidden])'])) { e.preventDefault(); return; }
  }

  if (isGalleryPage()) {
    if (e.key === 'F') {
      if (clickFirstSelector(['#fav-filter-btn'])) { e.preventDefault(); return; }
    }
    if (e.key === 'R') {
      if (clickFirstSelector(['#random-sort-btn'])) { e.preventDefault(); return; }
    }
    if (e.key === 'V') {
      if (clickFirstSelector(['#select-mode-btn'])) { e.preventDefault(); return; }
    }
    if (e.key === '-' || e.key === '=') {
      if (stepThumbSize(e.key === '=' ? 1 : -1)) { e.preventDefault(); return; }
    }
    if (e.key === 'O') { if (cycleSort()) { e.preventDefault(); return; } }
    if (e.key === 'D') { if (flipSortDirection()) { e.preventDefault(); return; } }
    if (e.key === 'S' && document.querySelector('#batch-bar:not(.visible)')) {
      if (openSaveSearchDialog()) { e.preventDefault(); return; }
    }
    if (e.key === 'Home') { if (jumpGridCursor('first')) { e.preventDefault(); return; } }
    if (e.key === 'End')  { if (jumpGridCursor('last'))  { e.preventDefault(); return; } }
  }

  // Held down with the question off, it would delete one image after another.
  if ((e.key === 'Delete' || e.key === 'Del') && !e.repeat) {
    if (batchBarVisible()) { e.preventDefault(); openBatchDeleteDialog('selection'); return; }
    if (clickFirstSelector([
      '#delete-image-btn',
      '#tag-batch-bar:not([hidden]) #btn-batch-delete',
      '#btn-detail-delete',
    ])) { e.preventDefault(); return; }
  }

  if (e.key === ' ') {
    if (keyHook('space', e)) return;
    var focusedCard = document.querySelector('.thumb-card.focused');
    if (focusedCard) {
      var cb = focusedCard.querySelector('.thumb-checkbox');
      if (cb) {
        e.preventDefault();
        cb.checked = !cb.checked;
        pickCheckbox(cb);
        writeSelection();
        updateBatchBar();
      }
      return;
    }
    // A click, not .checked: the tags page wires selection in its own script.
    var focusedRow = document.querySelector('.tag-row.focused');
    if (focusedRow) {
      var rowBox = focusedRow.querySelector('.tag-select');
      if (rowBox) { e.preventDefault(); rowBox.click(); }
    }
    return;
  }

  if (e.key === 'Backspace' && isBackPage()) {
    e.preventDefault();
    detailBack();
    return;
  }
  if (e.key === 'Backspace' && isTagDetailPage()) {
    var tdBack = document.getElementById('tag-detail-page');
    e.preventDefault();
    window.location.href = (tdBack && tdBack.dataset.escBack) || '/tags';
    return;
  }

  if (e.key === 'o') {
    if (isDetailPage()) {
      var openA = document.getElementById('detail-open');
      if (openA) { e.preventDefault(); openA.click(); return; }
    } else {
      var foc = document.querySelector('.thumb-card.focused a');
      if (foc) { e.preventDefault(); window.location.href = foc.href; return; }
    }
  }

  var navStep = {
    h: [-1, 0], l: [1, 0], k: [0, -1], j: [0, 1],
    ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1],
  }[e.key];
  if (navStep) {
    var dx = navStep[0], dy = navStep[1];
    var forward = dx + dy > 0;
    var arrow = e.key.startsWith('Arrow');
    if (focusedTagRow()) {
      e.preventDefault();
      cycleTagFocus(forward ? 1 : -1);
      return;
    }
    var kind = isDetailPage() ? 'image' : isTagDetailPage() ? 'tag' : '';
    if (kind) {
      // Up and Down arrows keep their native scroll; j and k step
      // prev/next like h and l.
      if ((!arrow || dy === 0) && navDetailArrow(forward ? 'next' : 'prev', kind)) {
        e.preventDefault();
        return;
      }
      if (arrow) return;
    } else if (isGalleryPage() && moveGridCursor(dx, dy)) {
      e.preventDefault();
      return;
    } else if (isTagsPage() && dy !== 0 && moveTagRowCursor(dy)) {
      e.preventDefault();
      return;
    }
  }

  if (e.key === 'Enter') {
    var focusedTag = focusedTagRow();
    if (focusedTag) {
      e.preventDefault();
      var idx = tagFocusRows().indexOf(focusedTag);
      if (idx >= 0) document.body.dataset.tagFocusIdx = String(idx);
      var tagBtn = focusedTag.querySelector('.tag-entry-remove');
      if (tagBtn) tagBtn.click();
      return;
    }
    var focusedCard = document.querySelector('.thumb-card.focused a');
    if (focusedCard) { window.location.href = focusedCard.href; return; }
    var tagLink = document.querySelector('.tag-row.focused .tag-name-cell a');
    if (tagLink) { window.location.href = tagLink.href; return; }
  }
});

document.addEventListener('click', function(e) {
  var link = e.target.closest('.back-link');
  if (!link) return;
  if (detailRefBack()) e.preventDefault();
});

// The image a delete opens keeps its own Delete still for a moment: the end
// of a double click would take it before anyone looked at it.
var deleteHeldUntil = 0;

function holdDelete() {
  if (readStash(appKey('image_deleted'), stashStalenessMs, true)) deleteHeldUntil = performance.now() + 500;
}
holdDelete();
window.addEventListener('pageshow', function(e) { if (e.persisted) holdDelete(); });

document.body.addEventListener('htmx:beforeRequest', function(e) {
  if (e.detail.elt.id === 'delete-image-btn') writeStash(appKey('image_deleted'), {});
});

document.addEventListener('click', function(e) {
  if (e.timeStamp >= deleteHeldUntil || !e.target.closest('#delete-image-btn')) return;
  e.preventDefault();
  e.stopImmediatePropagation();
}, true);

// history.back, not HX-Redirect: a redirect pushes a fresh entry and
// drops the ref chain behind it.
document.body.addEventListener('delete-go-back', function(e) {
  if (history.length > 1) { history.back(); return; }
  var fallback = e.detail && e.detail.fallback;
  if (fallback) window.location.href = fallback;
});

function restoreGalleryFocusFromHash() {
  var m = window.location.hash.match(/^#img-(\d+)$/);
  if (!m) return;
  var card = document.querySelector('.thumb-card[data-id="' + m[1] + '"]');
  if (!card) return;
  var cards = Array.from(document.querySelectorAll('.thumb-card'));
  setFocused(cards, cards.indexOf(card));
}
document.addEventListener('DOMContentLoaded', restoreGalleryFocusFromHash);

document.addEventListener('input', function(e) {
  if (e.target.id !== 'tag-input') return;
  var slot = document.getElementById('detail-flash');
  if (slot && slot.querySelector('.flash-err')) slot.innerHTML = '';
});

// The live search leaves the sidebar's filter links on a stale q, and htmx
// fixes a boosted link's path at process time, so it is rewritten per request.
function sidebarFilterQ(url) {
  const input = document.querySelector('#sidebar-inner form input[name=q]');
  if (!input) return null;
  url.searchParams.set('q', input.value);
  return url.pathname + '?' + url.searchParams.toString();
}

document.body.addEventListener('htmx:configRequest', function(e) {
  if (activeGallery()) e.detail.headers[galleryHeader()] = activeGallery();
});

document.body.addEventListener('htmx:configRequest', function(e) {
  const elt = e.detail.elt;
  if (!elt || !elt.matches || !elt.matches('#sidebar-inner a.filter-btn')) return;
  const path = sidebarFilterQ(new URL(e.detail.path, window.location.origin));
  if (path) e.detail.path = path;
});

// A Back restores markup, not values: the boxes a swap never re-renders
// would keep the first page's query.
document.body.addEventListener('htmx:historyRestore', function() {
  const params = new URLSearchParams(window.location.search);
  const form = document.getElementById('search-form');
  if (form && document.getElementById('gallery-grid')) {
    const input = document.getElementById('search-input');
    if (input) input.value = params.get('q') || '';
    let seedEl = form.querySelector('input[name="seed"]');
    const seed = params.get('seed');
    if (seed && !seedEl) {
      seedEl = document.createElement('input');
      seedEl.type = 'hidden';
      seedEl.name = 'seed';
      form.appendChild(seedEl);
    }
    if (seed) seedEl.value = seed;
    else if (seedEl) seedEl.remove();
    readSelection();
    syncSelectionBoxes();
    updateBatchBar();
    pruneSelection();
    initInboxUpload();
  }
  ['tags-q-input', 'collections-q-input'].forEach(function(id) {
    const el = document.getElementById(id);
    if (el) el.value = params.get('q') || '';
  });
});

// htmx does not swap error responses, but a job-conflict 409's body is
// the inline flash.
document.body.addEventListener('htmx:beforeSwap', function(e) {
  const xhr = e.detail.xhr;
  if (!xhr || xhr.status !== 409) return;
  if (galleryHeader() && xhr.getResponseHeader(galleryHeader())) {
    showPageNotice(xhr.responseText);
    return;
  }
  if (!/^text\/html/.test(xhr.getResponseHeader('Content-Type') || '')) e.detail.serverResponse = escapeHTML(xhr.responseText);
  e.detail.shouldSwap = true;
});

document.addEventListener('input', function(e) {
  if (!e.target.matches || !e.target.matches('#sidebar-inner form input[name=q]')) return;
  document.querySelectorAll('#sidebar-inner a.filter-btn').forEach(function(a) {
    const href = sidebarFilterQ(new URL(a.getAttribute('href'), window.location.origin));
    if (href) a.setAttribute('href', href);
  });
});

const isQueryOp = t => /^(or|and)$/i.test(t);
const isGroupOpen = t => t === '(' || t === '-(';

// AND binds tighter than OR, so a term added after a top-level OR would
// only join its last side.
function hasTopLevelOr(terms) {
  let depth = 0;
  return terms.some(t => {
    if (isGroupOpen(t)) depth++;
    else if (t === ')') depth = Math.max(depth - 1, 0);
    return depth === 0 && /^or$/i.test(t);
  });
}

// Drops the empty groups and dangling operators a removed term leaves.
function tidyQueryTerms(terms) {
  for (let i = 0; i < terms.length;) {
    const prev = terms[i - 1], t = terms[i], next = terms[i + 1];
    if (isGroupOpen(t) && next === ')') {
      const negated = t === '(' && (prev === '-' || /^not$/i.test(prev || ''));
      terms.splice(negated ? i - 1 : i, negated ? 3 : 2);
    } else if (isQueryOp(t) && (!prev || !next || isQueryOp(next) || next === ')' || isGroupOpen(prev))) {
      terms.splice(i, 1);
    } else {
      i++;
      continue;
    }
    i = 0;
  }
  return terms;
}

// A quoted span stays inside its term, as the search parser reads it.
function queryTerms(q) {
  const space = c => c === ' ' || c === '\t';
  const skipQuoted = j => {
    for (j++; j < q.length && q[j] !== '"'; j++) if (q[j] === '\\') j++;
    return Math.min(j + 1, q.length);
  };
  const terms = [];
  for (let i = 0; i < q.length;) {
    if (space(q[i])) { i++; continue; }
    let j = i;
    while (q[j] === '-') j++;
    if (q[j] === '"') {
      j = skipQuoted(j);
    } else {
      for (; j < q.length && !space(q[j]); j++) {
        const opens = q[j] === ':' || q[j] === '=' && q.slice(i, j).indexOf(':') > 0;
        if (opens && q[j + 1] === '"') { j = skipQuoted(j + 1); break; }
      }
    }
    terms.push(q.slice(i, j));
    i = j;
  }
  return terms;
}

function queryTermKey(t) {
  const m = /^([^\s":]+:)?"(.*)"$/.exec(t);
  if (!m) return t.toLowerCase();
  const name = m[2].replace(/\\(["\\])/g, '$1').toLowerCase().trim().replace(/\s+/g, '_');
  return (m[1] || '').toLowerCase() + name;
}

// The button's term is category:name, but the query may hold the bare
// name, so both forms are removed.
document.addEventListener('click', function(e) {
  const btn = e.target.closest('.tag-add-btn');
  if (!btn) return;
  e.preventDefault();
  const tagName = btn.dataset.tag;
  if (!tagName) return;
  const si = document.getElementById('search-input');
  if (!si) return;
  const colon = tagName.indexOf(':');
  const bare = colon >= 0 ? tagName.slice(colon + 1) : tagName;
  const terms = queryTerms(si.value);
  if (btn.classList.contains('active')) {
    const keys = [tagName, bare].map(queryTermKey);
    si.value = tidyQueryTerms(terms.filter(t => !keys.includes(queryTermKey(t)))).join(' ');
  } else {
    // A query that ends on an operator is waiting for this term.
    const last = terms[terms.length - 1] || '';
    if (last === '-') {
      // A lone - only negates the term it touches.
      si.value = terms.slice(0, -1).concat('-' + tagName).join(' ');
    } else {
      const wrap = hasTopLevelOr(terms) && !(isQueryOp(last) || /^not$/i.test(last) || isGroupOpen(last));
      si.value = (wrap ? ['('].concat(terms, ')') : terms).concat(tagName).join(' ');
    }
  }
  submitSearch();
});

function applyCategoryCollapsed(group, collapsed) {
  const list = group.querySelector('.tag-list-sidebar');
  if (!list) return;
  list.style.display = collapsed ? 'none' : '';
  const indicator = group.querySelector('.cat-collapse');
  if (indicator) {
    indicator.textContent = collapsed ? '▸' : '▾';
    indicator.title = collapsed ? 'Expand' : 'Collapse';
  }
}

function categoryCookieKey(name) {
  return '__cat__:' + asciiLower(name || '');
}

document.addEventListener('click', function(e) {
  const header = e.target.closest('.tag-group-header');
  if (!header) return;
  const group = header.closest('.tag-group');
  if (!group) return;
  const list = group.querySelector('.tag-list-sidebar');
  if (!list) return;
  const collapsed = list.style.display === 'none';
  applyCategoryCollapsed(group, !collapsed);
  const state = getFolderCookie();
  const key = categoryCookieKey(group.dataset.cat);
  if (collapsed) state.delete(key);
  else state.add(key);
  setFolderCookie(state);
});

// Blurred so the keydown router, which ignores keys while an input has
// focus, still sees the next shortcut.
document.addEventListener('change', function(e) {
  if (!e.target.classList.contains('thumb-checkbox')) return;
  pickCheckbox(e.target);
  writeSelection();
  updateBatchBar();
  e.target.blur();
});

function forEachClusterCheckbox(header, fn) {
  var node = header.nextElementSibling;
  while (node && !node.classList.contains('thumb-cluster-header')) {
    var cb = node.querySelector ? node.querySelector('.thumb-checkbox') : null;
    if (cb) fn(cb);
    node = node.nextElementSibling;
  }
}

document.addEventListener('click', function(e) {
  var sel = e.target.closest('[data-cluster-select]');
  var uns = e.target.closest('[data-cluster-unselect]');
  if (!sel && !uns) return;
  e.preventDefault();
  var header = (sel || uns).closest('.thumb-cluster-header');
  if (!header) return;
  var target = !!sel;
  forEachClusterCheckbox(header, function(cb) { cb.checked = target; pickCheckbox(cb); });
  writeSelection();
  updateBatchBar();
});

// A cluster's batch may run past this page, so its ids come from a search
// of its own range.
document.addEventListener('click', function(e) {
  var btn = e.target.closest ? e.target.closest('[data-cluster-all]') : null;
  if (!btn) return;
  e.preventDefault();
  btn.disabled = true;
  var headers = pageHeaders();
  headers['Accept'] = 'application/json';
  fetch('/internal/search/ids', {
    method: 'POST',
    headers: headers,
    body: new URLSearchParams({q: btn.dataset.clusterAll, _csrf: getCSRFToken()}).toString(),
  }).then(function(res) {
    if (sessionLost(res)) {
      showLoginNotice();
      return null;
    }
    if (res.status === 409 && staleAnswer(res)) {
      res.text().then(showPageNotice);
      return null;
    }
    if (!res.ok) throw new Error('ids');
    return res.json();
  }).then(function(data) {
    if (!data) return;
    var ids = data.ids.map(String);
    ids.forEach(function(v) {
      if (pickedIDs.indexOf(v) === -1) pickedIDs.push(v);
    });
    var header = btn.closest('.thumb-cluster-header');
    if (header) header.clusterAllIDs = ids;
    selectAllMatching = false;
    writeSelection();
    syncSelectionBoxes();
    updateBatchBar();
    if (data.truncated) {
      setFlashText(document.getElementById('gallery-flash'), 'err',
        'Batch too large: the first ' + ids.length + ' are selected.');
    }
  }).catch(function() {
    setFlashText(document.getElementById('gallery-flash'), 'err', 'Could not read the batch.');
  }).finally(function() {
    btn.disabled = false;
  });
});

var lastPickedCard = null;

// Ctrl/Cmd toggles like a plain click rather than opening a tab; Alt
// belongs to the band, which reads it as subtract.
document.addEventListener('click', function(e) {
  if (e.button !== 0 || e.altKey) return;
  var grid = document.getElementById('gallery-grid');
  if (!grid || !grid.classList.contains('batch-active')) return;
  var link = e.target.closest('.thumb-link');
  if (!link) return;
  var card = link.closest('.thumb-card');
  if (!card) return;
  var cb = card.querySelector('.thumb-checkbox');
  if (!cb) return;
  e.preventDefault();
  var cards = Array.prototype.slice.call(grid.querySelectorAll('.thumb-card'));
  var to = cards.indexOf(card);
  var from = lastPickedCard ? cards.indexOf(lastPickedCard) : -1;
  if (e.shiftKey && from !== -1 && from !== to) {
    var want = !cb.checked;
    cards.slice(Math.min(from, to), Math.max(from, to) + 1).forEach(function(c) {
      var box = c.querySelector('.thumb-checkbox');
      if (!box) return;
      box.checked = want;
      pickCheckbox(box);
    });
  } else {
    cb.checked = !cb.checked;
    pickCheckbox(cb);
  }
  lastPickedCard = card;
  writeSelection();
  updateBatchBar();
});

// A drag only adds (Alt subtracts), so an accidental drag cannot wipe a
// selection.
var marquee = null;

function marqueeCells(grid, origin) {
  return Array.prototype.map.call(grid.querySelectorAll('.thumb-card'), function(card) {
    var r = card.getBoundingClientRect();
    return {
      cb: card.querySelector('.thumb-checkbox'),
      x: r.left - origin.left, y: r.top - origin.top, w: r.width, h: r.height,
    };
  });
}

function marqueePaint() {
  var m = marquee;
  var x = Math.min(m.x0, m.x1), y = Math.min(m.y0, m.y1);
  var w = Math.abs(m.x1 - m.x0), h = Math.abs(m.y1 - m.y0);
  if (!m.box) {
    m.box = document.createElement('div');
    m.box.className = 'marquee';
    m.grid.appendChild(m.box);
  }
  m.box.style.left = x + 'px';
  m.box.style.top = y + 'px';
  m.box.style.width = w + 'px';
  m.box.style.height = h + 'px';
  m.cells.forEach(function(c, i) {
    if (!c.cb) return;
    var hit = !(c.x > x + w || c.x + c.w < x || c.y > y + h || c.y + c.h < y);
    var on = m.mode === 'add' ? (m.was[i] || hit) : (m.was[i] && !hit);
    if (c.cb.checked !== on) {
      c.cb.checked = on;
      pickCheckbox(c.cb);
    }
  });
  updateBatchBar();
}

document.addEventListener('mousedown', function(e) {
  if (e.button !== 0 || window.matchMedia('(pointer: coarse)').matches) return;
  var grid = e.target.closest('.thumb-grid');
  // Links are fair game, or the band could only start in the gaps between
  // cards.
  if (!grid || e.target.closest('button, input')) return;
  var origin = grid.getBoundingClientRect();
  marquee = {
    grid: grid, box: null, moved: false,
    x0: e.clientX - origin.left, y0: e.clientY - origin.top,
    x1: e.clientX - origin.left, y1: e.clientY - origin.top,
    mode: e.altKey ? 'sub' : 'add',
    cells: marqueeCells(grid, origin),
  };
  marquee.was = marquee.cells.map(function(c) { return !!(c.cb && c.cb.checked); });
  // Without this the drag turns into a native link drag or a text selection.
  e.preventDefault();
  document.body.classList.add('marquee-active');
});

document.addEventListener('mousemove', function(e) {
  if (!marquee) return;
  // Re-read on every move: the grid may have scrolled under the pointer.
  var origin = marquee.grid.getBoundingClientRect();
  marquee.x1 = e.clientX - origin.left;
  marquee.y1 = e.clientY - origin.top;
  if (Math.abs(marquee.x1 - marquee.x0) > 4 || Math.abs(marquee.y1 - marquee.y0) > 4) {
    marquee.moved = true;
  }
  // Nothing is painted before the threshold, so a click that moves a
  // little stays a click.
  if (!marquee.moved) return;
  var content = document.getElementById('content');
  if (content) {
    var cr = content.getBoundingClientRect();
    if (e.clientY < cr.top + 40) content.scrollTop -= 12;
    else if (e.clientY > cr.bottom - 40) content.scrollTop += 12;
  }
  marqueePaint();
});

document.addEventListener('mouseup', function() {
  if (!marquee) return;
  var moved = marquee.moved;
  if (marquee.box) marquee.box.remove();
  marquee = null;
  document.body.classList.remove('marquee-active');
  writeSelection();
  updateBatchBar();
  // The release also fires a click on the card under it, which would undo
  // the band's last cell.
  if (moved) marqueeSwallowUntil = Date.now() + 100;
});

var marqueeSwallowUntil = 0;

document.addEventListener('click', function(e) {
  if (Date.now() >= marqueeSwallowUntil) return;
  if (!e.target.closest || !e.target.closest('.thumb-grid')) return;
  e.preventDefault();
  e.stopPropagation();
}, true);

// Null while the batch runs past this page and its ids have not been fetched.
function clusterAllIDs(header) {
  if (header.clusterAllIDs) return header.clusterAllIDs;
  if (!header.hasAttribute('data-cluster-whole')) return null;
  var ids = [];
  forEachClusterCheckbox(header, function(cb) { ids.push(cb.value); });
  return ids;
}

function updateClusterButtons() {
  document.querySelectorAll('.thumb-cluster-header[data-cluster-start]').forEach(function(header) {
    var total = 0, checked = 0;
    forEachClusterCheckbox(header, function(cb) {
      total++;
      if (cb.checked) checked++;
    });
    var sel = header.querySelector('[data-cluster-select]');
    var uns = header.querySelector('[data-cluster-unselect]');
    var all = header.querySelector('[data-cluster-all]');
    if (sel) sel.hidden = total > 0 && checked === total;
    if (uns) uns.hidden = checked === 0;
    if (all) {
      var ids = clusterAllIDs(header);
      all.hidden = !!ids && ids.length > 0 && ids.every(function(id) {
        return pickedIDs.indexOf(id) !== -1;
      });
    }
  });
}

// Ids, not checkboxes: a selection spans pages. Pick order is the order a
// numbering job walks, so a re-pick keeps its place.
var pickedIDs = [];
// When set, the scope is the query, re-resolved on the server, not the ids.
var selectAllMatching = false;
var selectMode = false;

// Read this, not selectMode: a selection arms the grid without the toggle.
function selectionArmed() {
  return selectMode || selectAllMatching || pickedIDs.length > 0;
}

// The toggle shows armed while anything is picked, so switching it off
// clears the selection.
function toggleSelectMode() {
  if (selectionArmed()) {
    selectMode = false;
    clearSelection();
    return;
  }
  selectMode = true;
  updateBatchBar();
}

// Does not persist: the caller writes once when done, so a whole page is
// one write.
function pickCheckbox(cb) {
  var at = pickedIDs.indexOf(cb.value);
  if (cb.checked) {
    if (at === -1) pickedIDs.push(cb.value);
  } else if (at !== -1) {
    pickedIDs.splice(at, 1);
  }
  // A single toggle narrows the pick, which the whole-search scope cannot
  // describe.
  selectAllMatching = false;
}

// Every box is set: across a reload a browser restores form state by
// position, which after rows drop lands on the wrong ones. A whole-search
// scope takes the ids on screen so a toggle can narrow from them.
function syncSelectionBoxes() {
  document.querySelectorAll('.thumb-checkbox').forEach(function(cb) {
    var picked = pickedIDs.indexOf(cb.value) !== -1;
    if (selectAllMatching && !picked) {
      pickedIDs.push(cb.value);
      picked = true;
    }
    cb.checked = picked;
  });
}

function updateBatchBar() {
  const onPage = document.querySelectorAll('.thumb-checkbox:checked').length;
  const total = document.querySelectorAll('.thumb-checkbox').length;
  const active = selectAllMatching || pickedIDs.length > 0;
  // A pick enters the mode the toggle does, so None or an Invert that
  // empties the page leaves it up either way.
  if (active) selectMode = true;
  const armed = selectionArmed();
  const bar = document.getElementById('batch-bar');
  const pluginBar = document.getElementById('plugin-batch-bar');
  const grid = document.getElementById('gallery-grid');
  if (bar) {
    // Shown while armed, .visible only with a scope: the keyboard router
    // reads .visible.
    bar.hidden = !armed;
    bar.classList.toggle('visible', active);
  }
  // Plugins post a list of ids, so a whole-search scope leaves them unlit.
  if (pluginBar) {
    pluginBar.hidden = !armed;
    pluginBar.classList.toggle('visible', active && !selectAllMatching);
  }
  if (grid) grid.classList.toggle('batch-active', armed);
  const invert = document.getElementById('batch-invert');
  if (invert) invert.disabled = selectAllMatching;
  const modeBtn = document.getElementById('select-mode-btn');
  if (modeBtn) modeBtn.setAttribute('aria-pressed', String(armed));
  const matching = matchingTotal();
  const countEl = document.getElementById('batch-count');
  if (countEl) {
    countEl.hidden = !active;
    countEl.textContent = selectAllMatching
      ? 'All ' + (matching === null ? '…' : matching) + ' matching selected'
      : pickedIDs.length + ' selected' +
        (pickedIDs.length > onPage ? ' · ' + onPage + ' on this page' : '');
  }
  // Offered only once the whole page is picked, as the step up from it.
  const escalate = document.getElementById('batch-select-all-matching');
  if (escalate) {
    escalate.textContent = 'Select all ' + matching + ' matching';
    escalate.hidden = selectAllMatching || total === 0 || onPage < total || matching <= total;
  }
  updateClusterButtons();
}

// Read off .result-count, which each htmx search swaps out of band; the
// batch bar is not re-rendered. null while a deferred count is loading.
function matchingTotal() {
  var el = document.querySelector('.result-count');
  var m = el && el.textContent.match(/(\d+)/);
  return m ? parseInt(m[1], 10) : null;
}

// A count that loads after the grid lands without a grid settle; a batch
// dialog opened before it still shows the ellipsis.
document.body.addEventListener('htmx:oobAfterSwap', function(e) {
  if (!e.detail || !e.detail.target || e.detail.target.id !== 'result-matches') return;
  updateBatchBar();
  document.querySelectorAll('dialog[open]').forEach(function(dlg) {
    var prefix = dlg.id.replace(/-dialog$/, '');
    var scopeEl = document.getElementById(prefix + '-scope');
    if (scopeEl && scopeEl.value === 'search') {
      scopeCount('search', document.getElementById(prefix + '-count'), document.getElementById(prefix + '-noun'));
    }
  });
});

function clearSelection() {
  pickedIDs = [];
  selectAllMatching = false;
  writeSelection();
  syncSelectionBoxes();
  updateBatchBar();
}

// The page only: picks on other pages are not on screen to reconsider.
function pickPage(want) {
  document.querySelectorAll('.thumb-checkbox').forEach(function(cb) {
    cb.checked = want(cb);
    pickCheckbox(cb);
  });
  writeSelection();
  updateBatchBar();
}

function selectAll() { pickPage(function() { return true; }); }

function invertSelection() { pickPage(function(cb) { return !cb.checked; }); }

// Minutes, not seconds: a batch job's reload can come long after the click.
var selectionStashMs = 300000;

// Part of every stash key: ids are per gallery, and after a switch the
// same URL is another library.
function activeGallery() {
  return (document.body && document.body.dataset.gallery) || '';
}

// The page names the header its gallery is sent in, so no name is fixed here.
function galleryHeader() {
  return (document.body && document.body.dataset.galleryHeader) || '';
}
if (galleryHeader()) scopeHeaders[galleryHeader()] = activeGallery;

function appKey(name) {
  return document.documentElement.dataset.app + '_' + name;
}

// From the URL, not the box, which may hold an unsubmitted query. Sort
// and page stay out so paging keeps the pick.
function selectionKey() {
  return activeGallery() + location.pathname + '?q=' + (new URLSearchParams(location.search).get('q') || '');
}

function writeSelection() {
  writeStash(appKey('selection'), {ids: pickedIDs, all: selectAllMatching, url: selectionKey()});
}

function readSelection() {
  var stash = readStash(appKey('selection'), selectionStashMs);
  if (!stash || !stash.ids || stash.url !== selectionKey()) {
    pickedIDs = [];
    selectAllMatching = false;
    return;
  }
  pickedIDs = stash.ids;
  selectAllMatching = !!stash.all;
}

// A batch edit or another client can take a pick out of the listing while
// the URL that keys the stash stays the same. The rows on screen match, so
// only the others are asked about.
function pruneSelection() {
  if (selectAllMatching || !document.getElementById('gallery-grid')) return;
  var onScreen = {};
  document.querySelectorAll('.thumb-checkbox').forEach(function(cb) { onScreen[cb.value] = true; });
  var away = pickedIDs.filter(function(id) { return !onScreen[id]; });
  if (away.length === 0) return;
  var key = selectionKey();
  var q = new URLSearchParams(location.search).get('q') || '';
  var headers = pageHeaders();
  headers['Accept'] = 'application/json';
  headers['HX-Request'] = 'true';
  fetch('/internal/search/ids', {
    method: 'POST',
    headers: headers,
    body: new URLSearchParams({q: q, ids: away.join(','), _csrf: getCSRFToken()}).toString(),
  }).then(function(res) {
    return res.ok ? res.json() : null;
  }).then(function(data) {
    if (!data || selectAllMatching || key !== selectionKey()) return;
    var gone = {};
    away.forEach(function(id) { gone[id] = true; });
    data.ids.forEach(function(id) { delete gone[id]; });
    pickedIDs = pickedIDs.filter(function(id) { return !gone[id]; });
    writeSelection();
    updateBatchBar();
  }).catch(function() {});
}

// For the /tags rows only; the gallery persists its own selection on
// every change.
function stashSelection(ids) {
  writeStash(appKey('tag_selection'), {ids: ids, url: tagSelectionKey()});
}

function tagSelectionKey() {
  return activeGallery() + location.pathname + location.search;
}

function takeTagStash() {
  var stash = readStash(appKey('tag_selection'), selectionStashMs, true);
  if (!stash || !stash.ids || stash.url !== tagSelectionKey()) return [];
  return stash.ids;
}

document.addEventListener('DOMContentLoaded', function() {
  readSelection();
  var mode = readStash(appKey('select_mode'), 30000, true);
  if (mode && mode.url === selectionKey()) selectMode = true;
  syncSelectionBoxes();
  var tagIDs = takeTagStash();
  document.querySelectorAll('.tag-select').forEach(function(cb) {
    cb.checked = tagIDs.indexOf(cb.value) !== -1;
  });
  updateBatchBar();
  pruneSelection();
  if (typeof updateTagBatchBar === 'function') updateTagBatchBar();
});

document.addEventListener('click', function(e) {
  if (!e.target.closest || !e.target.closest('#batch-select-all-matching')) return;
  e.preventDefault();
  selectAllMatching = true;
  writeSelection();
  updateBatchBar();
});

function sidebarTagRows() {
  return Array.from(document.querySelectorAll('#tag-groups .tag-entry[data-tag-id]'));
}

// Implied tags are skipped: they cannot be removed apart from the tag
// that implies them.
function tagFocusRows() {
  return sidebarTagRows().filter(function(li) { return !li.classList.contains('tag-entry-implied'); });
}

function focusedTagRow() {
  return document.querySelector('#tag-groups .tag-entry.focused');
}

function enterTagFocusMode() {
  var items = tagFocusRows();
  if (!items.length) return;
  if (focusedTagRow()) return;
  revealSidebarFor(items[0]);
  items[0].classList.add('focused');
  items[0].scrollIntoView({block: 'nearest'});
  // On body so the mode survives an htmx swap that drops the row's .focused.
  document.body.classList.add('tag-focus');
}

function exitTagFocusMode() {
  document.querySelectorAll('#tag-groups .tag-entry.focused').forEach(function(li) {
    li.classList.remove('focused');
  });
  document.body.classList.remove('tag-focus');
}

function cycleTagFocus(step) {
  var items = tagFocusRows();
  if (!items.length) return;
  var current = focusedTagRow();
  var idx = current ? items.indexOf(current) : 0;
  idx = Math.max(0, Math.min(items.length - 1, idx + step));
  setFocused(items, idx);
}

function openSaveSearchDialog() {
  var dlg = document.getElementById('save-search-dialog');
  if (!dlg) return false;
  var si = document.getElementById('search-input');
  var sq = document.getElementById('save-search-query');
  var sp = document.getElementById('save-search-preview');
  if (si && sq) sq.value = si.value;
  if (si && sp) sp.textContent = si.value || '(empty)';
  var url = new URL(window.location.href);
  var ss = document.getElementById('save-search-sort');
  var so = document.getElementById('save-search-order');
  var se = document.getElementById('save-search-seed');
  var sortEl = document.getElementById('search-sort');
  if (ss) ss.value = url.searchParams.get('sort') || '';
  if (so) so.value = url.searchParams.get('order') || '';
  if (se) se.value = sortEl && sortEl.value === 'random' ? (url.searchParams.get('seed') || '') : '';
  document.getElementById('save-search-name').value = '';
  clearSlots('save-search-result');
  dlg.showModal();
  return true;
}

function refreshJobStatus() {
  var el = document.getElementById('job-status');
  if (!el || !window.htmx) return;
  el.setAttribute('hx-trigger', 'every 2s');
  window.htmx.process(el);
  window.htmx.ajax('GET', '/internal/job/status', {target: '#job-status', swap: 'outerHTML'});
}

document.addEventListener('click', function(e) {
  var btn = e.target.closest('.page-jump');
  if (!btn) return;
  e.preventDefault();
  var dlg = document.getElementById('page-jump-dialog');
  var input = document.getElementById('page-jump-input');
  var totalSpan = document.getElementById('page-jump-total');
  if (!dlg || !input) return;
  var current = btn.dataset.current || '1';
  // Empty while the gallery's count is still loading: any page goes, and
  // the server clamps one past the end.
  var total = btn.dataset.total || '';
  input.value = current;
  // data-max, not max: constraint validation would block the submit
  // before the clamp runs.
  input.dataset.max = total;
  if (totalSpan) totalSpan.textContent = total || '…';
  dlg.showModal();
  setTimeout(function() { input.focus(); input.select(); }, 0);
});

['mouseover', 'mouseout', 'focusin', 'focusout'].forEach(function(type) {
  document.addEventListener(type, function(e) {
    var el = e.target.closest ? e.target.closest('[data-edge]') : null;
    var graph = el && el.closest('.deriv-graph');
    if (!graph) return;
    var on = type === 'mouseover' || type === 'focusin';
    graph.querySelectorAll('[data-edge="' + el.dataset.edge + '"]').forEach(function(peer) {
      peer.classList.toggle('deriv-edge-lit', on);
    });
  });
});

// Only the form's own 204 closes: htmx events bubble, and an empty
// suggest answer from an input inside is a 204 too.
function onExternalEditResponse(event, dialogID) {
  if (!event || !event.detail || !event.detail.xhr) return;
  if (!event.detail.elt || event.detail.elt.tagName !== 'FORM') return;
  if (event.detail.xhr.status !== 204) return;
  var dlg = document.getElementById(dialogID);
  if (dlg) dlg.close();
}

document.addEventListener('click', function(e) {
  var btn = e.target.closest && e.target.closest('.markup-bar [data-wrap]');
  if (!btn) return;
  var ta = document.getElementById(btn.closest('.markup-bar').dataset.target);
  if (!ta) return;
  var kind = btn.dataset.wrap, start = ta.selectionStart, end = ta.selectionEnd;
  var sel = ta.value.slice(start, end), open, close, caret;
  if (kind === 'image') {
    open = '[image:'; close = ']'; sel = ''; caret = start + open.length;
  } else if (kind === 'tag' || kind === 'url') {
    open = '[' + kind + '=]'; close = '[/' + kind + ']'; caret = start + open.length - 1;
  } else {
    open = '[' + kind + ']'; close = '[/' + kind + ']'; caret = start + open.length + sel.length;
  }
  ta.value = ta.value.slice(0, start) + open + sel + close + ta.value.slice(end);
  ta.focus();
  ta.setSelectionRange(caret, caret);
});

// The URL is copied, not rebuilt: it carries the back context.
function submitPageJump(inputId) {
  var input = document.getElementById(inputId || 'page-jump-input');
  if (!input) return;
  var p = parseInt(input.value, 10);
  if (!p || p < 1) p = 1;
  var max = parseInt(input.dataset.max, 10);
  if (max && p > max) p = max;
  var u = new URL(window.location.href);
  u.searchParams.set('page', String(p));
  ['at', 'after', 'before'].forEach(function(k) { u.searchParams.delete(k); });
  window.location.href = u.toString();
}

// Page 1: the page number in the URL indexes the listing at the old size.
function setPageSize(size) {
  postForm('/internal/view-prefs', {page_size: size}, {
    onOK: function() {
      if (selectMode) writeStash(appKey('select_mode'), {url: selectionKey()});
      var u = new URL(location.href);
      u.searchParams.set('page', '1');
      ['at', 'after', 'before'].forEach(function(k) { u.searchParams.delete(k); });
      location.href = u.toString();
    }
  });
}

function setThumbSize(size) {
  var grid = document.querySelector('.thumb-grid');
  if (grid) {
    grid.classList.toggle('thumb-sm', size === 's');
    grid.classList.toggle('thumb-lg', size === 'l');
  }
  document.querySelectorAll('#thumb-size-ramp button').forEach(function(b) {
    b.setAttribute('aria-pressed', String(b.dataset.thumb === size));
  });
  postForm('/internal/view-prefs', {thumb: size});
}

// Each path is encoded once and the list joined with commas behind a
// leading one; a value written encoded twice has no comma of its own and
// is read once more.
function getFolderCookie() {
  var m = document.cookie.match(new RegExp(appKey('folders') + '=([^;]*)'));
  if (!m) return new Set();
  var raw = m[1];
  try {
    if (raw.indexOf(',') < 0 && /%2C|%25/i.test(raw)) raw = decodeURIComponent(raw);
    return new Set(raw.split(',').filter(Boolean).map(decodeURIComponent));
  } catch (err) { return new Set(); }
}

function setFolderCookie(set) {
  document.cookie = appKey('folders') + '=,' + Array.from(set).map(encodeURIComponent).join(',') + '; path=/; max-age=31536000';
}

function setToggle(btn, open) {
  btn.textContent = open ? '▼' : '▶';
  btn.setAttribute('aria-expanded', open ? 'true' : 'false');
}

function toggleFolderItem(btn, targetId, path) {
  var list = document.getElementById(targetId);
  if (list) flipSection(btn, list, path || targetId, false);
}

// The cookie holds the sections toggled off their default, open or collapsed.
function flipSection(toggle, list, key, defaultOpen) {
  var opening = list.style.display === 'none';
  list.style.display = opening ? '' : 'none';
  setToggle(toggle, opening);
  var state = getFolderCookie();
  if (opening !== !!defaultOpen) state.add(key);
  else state.delete(key);
  setFolderCookie(state);
}

function initSectionToggle(toggleId, listId, cookieKey, forceOpen, defaultOpen) {
  var toggle = document.getElementById(toggleId);
  var list = document.getElementById(listId);
  if (!toggle || !list) return;
  var offDefault = getFolderCookie().has(cookieKey);
  if (defaultOpen) {
    if (offDefault) { list.style.display = 'none'; setToggle(toggle, false); }
  } else if (forceOpen || offDefault) {
    list.style.display = '';
    setToggle(toggle, true);
  }
  var clickToggle = function() { flipSection(toggle, list, cookieKey, defaultOpen); };
  // onclick, not addEventListener: this runs again on each settle that
  // holds the tree.
  toggle.onclick = clickToggle;
  var header = toggle.closest('.sidebar-section-header');
  var title = header && header.querySelector('.sidebar-section-title');
  if (title) title.onclick = clickToggle;
}

// folder: matches as SQLite's NOCASE does, A-Z only.
function asciiLower(s) {
  return s.replace(/[A-Z]/g, function(c) { return c.toLowerCase(); });
}

// Kept in JS, not the DOM: OOB swaps replace #sidebar-inner on every
// refresh, even with no URL change. Without it the URL-driven force-open
// undoes a collapse the operator just made.
var _lastInitedQuery = null;

function initFolderTree() {
  // DOMContentLoaded beats the lazy sidebar; an empty pass must not latch
  // the URL.
  if (!document.querySelector('.folder-toggle-btn')) return;

  var expanded = getFolderCookie();
  var currentQuery = window.location.search;
  var urlChanged = currentQuery !== _lastInitedQuery;
  _lastInitedQuery = currentQuery;

  var currentFolder = '';
  var urlParams = new URLSearchParams(currentQuery);
  var q = urlParams.get('q') || '';
  var folderMatch = q.match(/(?:^|\s)folder(?:only)?:(?:"([^"]+)"|([^\s]*))/);
  if (folderMatch) {
    currentFolder = asciiLower(folderMatch[1] || folderMatch[2]);
  }

  initSectionToggle('tags-toggle', 'tag-groups', '__tags__', false, true);
  document.querySelectorAll('.tag-group').forEach(function(group) {
    applyCategoryCollapsed(group, expanded.has(categoryCookieKey(group.dataset.cat)));
  });
  initSectionToggle('folder-tree-toggle', 'folder-tree-list', '__tree__', false);
  var sourceLabelMatch = q.match(/(?:^|\s)source:(?:"([^"]+)"|([^\s]+))/);
  var sourceLabelOpen = urlChanged && !!sourceLabelMatch;
  initSectionToggle('source-labels-toggle', 'source-labels-list', '__sources__', sourceLabelOpen);
  var treeToggle = document.getElementById('folder-tree-toggle');
  var treeList = document.getElementById('folder-tree-list');

  // onclick, not addEventListener: this runs again on each settle that
  // holds the tree.
  document.querySelectorAll('.folder-toggle-btn[data-path]').forEach(function(btn) {
    var path = btn.dataset.path;
    var targetId = btn.dataset.target || ('fc-' + path);
    var list = document.getElementById(targetId);
    if (!list) return;

    var low = asciiLower(path);
    var urlDriven = currentFolder && (currentFolder === low || currentFolder.startsWith(low + '/'));
    var shouldExpand = expanded.has(path) || (urlChanged && urlDriven);

    if (shouldExpand) {
      list.style.display = '';
      setToggle(btn, true);
      if (urlChanged && urlDriven && treeList) {
        treeList.style.display = '';
        if (treeToggle) setToggle(treeToggle, true);
      }
    }

    btn.onclick = function(e) {
      e.stopPropagation();
      toggleFolderItem(btn, targetId, path);
    };
  });
  restoreSidebarRow();
}

var sidebarRowLinks = '.folder-link, .folder-only-btn, .saved-search-link, .tag-link, .tag-add-btn';

function sidebarRowKey(el) {
  return el.dataset.tag || el.getAttribute('href');
}

function sidebarRowOffset(el) {
  return el.getBoundingClientRect().top - document.getElementById('sidebar').getBoundingClientRect().top;
}

document.addEventListener('click', function(e) {
  if (!e.target.closest) return;
  var el = e.target.closest('#sidebar :is(' + sidebarRowLinks + ')');
  if (!el || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
  writeStash(appKey('sidebar_row'), {
    url: el.href ? el.pathname + el.search : '', kind: el.classList[0], key: sidebarRowKey(el),
    offset: sidebarRowOffset(el), top: document.getElementById('sidebar').scrollTop
  });
}, true);

document.addEventListener('click', function(e) {
  if (e.target.matches && e.target.matches('#sidebar-toggle')) restoreSidebarRow();
});

function restoreSidebarRow() {
  var sidebar = document.getElementById('sidebar');
  if (!sidebar || !sidebar.offsetHeight) return;
  var row = readStash(appKey('sidebar_row'), 30000, true);
  if (!row || (row.url && row.url !== location.pathname + location.search)) return;
  var el = Array.from(sidebar.querySelectorAll('.' + row.kind)).find(function(a) {
    return sidebarRowKey(a) === row.key;
  });
  if (el) sidebar.scrollTop += sidebarRowOffset(el) - row.offset;
  else if (!row.url) sidebar.scrollTop = row.top;
}

document.addEventListener('DOMContentLoaded', initFolderTree);

function markInboxGrowth() {
  var nav = document.getElementById('inbox-nav');
  var count = document.getElementById('inbox-nav-count');
  if (!nav || !count) return;
  var n = parseInt((count.textContent.match(/\d+/) || ['0'])[0], 10);
  var key = appKey('inbox_seen') + ':' + (document.body.dataset.gallery || '');
  try {
    var seen = parseInt(localStorage.getItem(key) || '0', 10);
    if (nav.classList.contains('active') || n < seen) {
      localStorage.setItem(key, String(n));
    } else if (n > seen) {
      nav.classList.add('inbox-new');
    }
  } catch (e) {}
}
document.addEventListener('DOMContentLoaded', markInboxGrowth);
// An outerHTML swap, as [more] makes, settles each inserted row on its own.
var _folderSettledXhr = null;
document.addEventListener('htmx:afterSettle', function(e) {
  var el = e.detail.elt;
  if (!el || !el.querySelector || !el.querySelector('.folder-toggle-btn')) return;
  if (e.detail.xhr && e.detail.xhr === _folderSettledXhr) return;
  _folderSettledXhr = e.detail.xhr;
  initFolderTree();
});

function lastWordIndex(words) {
  for (var i = words.length - 1; i >= 0; i--) {
    if (words[i].trim() !== '') return i;
  }
  return -1;
}

function applyLabelSuggest(btn, key) {
  var label = btn.dataset[key];
  if (label == null) return;
  var input = suggestInputOf(btn);
  if (!input) return;
  input.value = label;
  input.focus();
}

// The chip cancels its mousedown so it never takes focus: activeElement
// must stay the field with the caret.
function insertToken(btn) {
  var ids = (btn.dataset.targets || '').split(/\s+/).filter(Boolean);
  var input = ids.indexOf((document.activeElement || {}).id) >= 0
    ? document.activeElement
    : document.getElementById(ids[0]);
  if (!input) return;
  var token = btn.dataset.token;
  var at = input.selectionStart == null ? input.value.length : input.selectionStart;
  var to = input.selectionEnd == null ? at : input.selectionEnd;
  if (input.value && input.value === input.dataset.picked && at === input.value.length) token = '/' + token;
  input.value = input.value.slice(0, at) + token + input.value.slice(to);
  input.focus();
  input.setSelectionRange(at + token.length, at + token.length);
  input.dispatchEvent(new Event('input', {bubbles: true}));
}

document.addEventListener('change', function(e) {
  if (e.isTrusted || !e.target.matches('.folder-picker-input input')) return;
  e.target.dataset.picked = e.target.value;
  e.target.setSelectionRange(e.target.value.length, e.target.value.length);
});

// A search scope has no picked ids: the server reads its first rows in the
// order the job walks, which the grid shows only on page 1.
function namePreviewVals(prefix, scope) {
  var scopeEl = document.getElementById(prefix + '-scope');
  var kind = scopeEl && scopeEl.value ? scopeEl.value : 'selection';
  var slot = document.getElementById(prefix + '-preview');
  var rows = parseInt(slot && slot.dataset.rows, 10) || 5;
  var vals = {
    folder: document.getElementById(prefix + '-folder-input').value,
    name: document.getElementById(prefix + '-name').value,
    scope: scope,
    rows: rows,
    total: scopeCount(kind, null, null) || ''
  };
  if (kind === 'search') {
    new URLSearchParams(searchScopeParts().join('&')).forEach(function(v, k) { vals[k] = v; });
    vals.kind = 'search';
  } else {
    vals.ids = pickedIDs.slice(0, rows).join(',');
  }
  return vals;
}

// A click, not a keystroke: a {md5} template hashes files that have no
// digest yet.
function showMoreNamePreview(btn) {
  var slot = btn.closest('[hx-get]');
  if (!slot) return;
  slot.dataset.rows = btn.dataset.rows;
  if (window.htmx) window.htmx.trigger(slot, 'preview');
}

function applySearchSuggest(tagName) {
  var si = document.getElementById('search-input');
  if (!si) return;
  var words = si.value.split(/(\s+)/);
  var lastWordIdx = lastWordIndex(words);
  if (lastWordIdx >= 0) {
    var last = words[lastWordIdx];
    var prefix = last.startsWith('-') ? '-' : '';
    words[lastWordIdx] = prefix + tagName;
  } else {
    words.push(tagName);
  }
  // A row ending in a colon or an operator waits for its value, so no
  // trailing space.
  var keepCursor = /^[^\s":]+:(.*([:<>=]|\.\.))?$/.test(tagName);
  si.value = words.join('') + (keepCursor ? '' : ' ');
  clearSlots('search-suggest');
  si.focus();
  // The synthetic input event makes htmx's input trigger fetch the next
  // level of hints.
  if (keepCursor) {
    si.dispatchEvent(new Event('input', { bubbles: true }));
  }
}

var refreshHolds = [];

function refreshHolder() {
  for (var i = 0; i < refreshHolds.length; i++) {
    var el = refreshHolds[i]();
    if (el) return el;
  }
  return null;
}

var _jobAutoClearTimer = null;
var _jobAutoClearFinishedAt = '';
var _lastReloadedFinishedAt = '';
function refreshGalleryGrid() {
  if (!document.getElementById('gallery-grid') || !window.htmx) return;
  var holder = refreshHolder();
  if (holder) { holder.addEventListener('close', refreshGalleryGrid, { once: true }); return; }
  var u = new URL(window.location.href);
  var focused = document.querySelector('.thumb-card.focused');
  window.htmx.ajax('GET', u.pathname + u.search, {target: '#gallery-grid', swap: 'innerHTML'}).then(function () {
    var card = focused && document.querySelector('.thumb-card[data-id="' + focused.dataset.id + '"]');
    var cards = Array.from(document.querySelectorAll('.thumb-card'));
    if (card) setFocused(cards, cards.indexOf(card));
  });
}

function inboxBusy() {
  var input = document.getElementById('inbox-upload-file-input');
  return !!(input && input.files && input.files.length);
}

// The first settle reports whatever job last finished, often before this
// page rendered, so its reload is skipped.
var _firstJobStatusSettle = true;
var _lastJobProcessed = -1;
var _lastChanges = -1;
// Set when an action starts a job, whose completion then reloads the
// page: the grid swap after a job intermittently fails to settle.
var _pendingGalleryReload = false;
var _pendingReloadShownAt = '';
var _pendingReloadFlash = '';
var _jobWhole = '';

// The relations hub computes its counters at render time, so only a
// reload updates them; a walker's delete-all runs as a job that can
// outlast its form's reload.
var jobReloads = {'relations-page': ['relations'], 'relations-walker-page': ['delete']};

// Ahead of the holder's own close handler, so a navigation it starts
// outruns the reload.
function reloadForJob() {
  var holder = refreshHolder();
  if (holder) { holder.addEventListener('close', reloadForJob, { once: true, capture: true }); return; }
  stashActionFlash(_pendingReloadFlash, 'ok');
  window.location.reload();
}

function armGalleryReload() {
  _pendingGalleryReload = true;
  _pendingReloadShownAt = (document.getElementById('job-status') || {dataset: {}}).dataset.finishedAt || '';
  refreshJobStatus();
}

document.addEventListener('click', function(e) {
  if (!e.target.closest('#job-status .job-done, #job-status .job-error')) return;
  var js = document.getElementById('job-status');
  _jobWhole = js.classList.toggle('job-whole') ? js.dataset.finishedAt || '-' : '';
});

document.body.addEventListener('htmx:afterSettle', function(e) {
  var el = e.detail.elt;

  // By afterSettle htmx has pushed the new URL, so readSelection keys on
  // the new listing.
  if (el && el.id === 'gallery-grid') {
    readSelection();
    syncSelectionBoxes();
    updateBatchBar();
    pruneSelection();
    restoreGalleryFocusFromHash();
    initInboxUpload();
    return;
  }

  if (!el || el.id !== 'job-status') return;
  el.classList.toggle('job-whole', _jobWhole !== '' && (el.dataset.finishedAt || '-') === _jobWhole);

  var ready = (el.dataset.ready || '').split(' ').filter(Boolean);
  ready.forEach(wakePlugin);
  sleepPlugins(ready);

  var firstSettle = _firstJobStatusSettle;
  _firstJobStatusSettle = false;

  var isDone = !!el.querySelector('.job-done');
  var isErr  = !!el.querySelector('.job-error');
  // On #job-status itself, where querySelector would never find it.
  var isRunning = el.classList.contains('job-running');
  var finishedAt = el.dataset.finishedAt || '';

  // The listed types advance Processed as they change the grid; changes
  // count what a sync or the watcher altered while any job runs.
  var jobType = el.dataset.jobType || '';
  var processed = parseInt(el.dataset.processed || '0', 10);
  var changes = parseInt(el.dataset.changes || '0', 10);
  var refreshDuringRun = jobType === 'delete' || jobType === 're-extract';
  if (!isRunning) {
    _lastJobProcessed = -1;
    _lastChanges = -1;
  } else {
    var needRefresh = false;
    if (refreshDuringRun && processed > 0 && processed !== _lastJobProcessed) {
      _lastJobProcessed = processed;
      needRefresh = true;
    }
    if (changes > 0 && changes !== _lastChanges) {
      _lastChanges = changes;
      needRefresh = true;
    }
    if (needRefresh && !inboxBusy()) {
      refreshGalleryGrid();
    }
  }

  var isIdle = !isDone && !isErr && !isRunning;

  if (isIdle) {
    _jobAutoClearFinishedAt = '';
    if (_jobAutoClearTimer) { clearTimeout(_jobAutoClearTimer); _jobAutoClearTimer = null; }
    return;
  }

  if ((isDone || isErr) && finishedAt && finishedAt !== _jobAutoClearFinishedAt) {
    _jobAutoClearFinishedAt = finishedAt;
    if (_jobAutoClearTimer) clearTimeout(_jobAutoClearTimer);
    _jobAutoClearTimer = setTimeout(function() {
      _jobAutoClearFinishedAt = '';
      dismissJobStatus();
    }, 30000);
  }

  if ((isDone || isErr) && 'keep' in el.dataset && window.importEnded && finishedAt !== _lastReloadedFinishedAt &&
      (!firstSettle || document.querySelector('[data-import-running]'))) {
    _lastReloadedFinishedAt = finishedAt;
    var ended = el.querySelector('.job-done, .job-error');
    importEnded(isErr ? 'err' : ended.classList.contains('job-partial') ? 'warn' : 'ok', ended.title);
    return;
  }

  if (isDone && _pendingGalleryReload && finishedAt !== _pendingReloadShownAt) {
    if (finishedAt) _lastReloadedFinishedAt = finishedAt;
    if (document.getElementById('gallery-grid') || document.getElementById('tags-page') || document.getElementById('tag-detail-page') || document.getElementById('collections-page')) {
      var pendingDone = el.querySelector('.job-done');
      _pendingReloadFlash = pendingDone ? jobDoneFlash(pendingDone) : '';
      // Left armed: reload() does not stop this script, and a navigation
      // is still pending.
      reloadForJob();
      return;
    }
    _pendingGalleryReload = false;
  }

  if (isDone && finishedAt && finishedAt !== _lastReloadedFinishedAt) {
    _lastReloadedFinishedAt = finishedAt;
    if (firstSettle) return;

    if (Object.keys(jobReloads).some(function(id) { return document.getElementById(id) && jobReloads[id].indexOf(jobType) >= 0; })) {
      window.location.reload();
      return;
    }

    // A check changes nothing, so the grid is left alone.
    var grid = jobType === 'check' ? null : document.getElementById('gallery-grid');
    if (grid) {
      var doneEl = el.querySelector('.job-done');
      if (doneEl) showActionFlash(jobDoneFlash(doneEl), 'ok');
      if (!inboxBusy()) refreshGalleryGrid();
    } else if (window.htmx && document.getElementById('footer-count-tags')) {
      window.htmx.ajax('GET', '/internal/footer-counts', {target: '#footer', swap: 'none'});
    }

    var imageTags = document.getElementById('image-tags');
    if (imageTags) {
      var imageId = imageTags.dataset.imageId;
      if (imageId && window.htmx) {
        // Every tag edit and view switch replaces #image-tags; a list read
        // before one of them must not undo it on screen.
        imageTags.addEventListener('htmx:beforeSwap', function(e) {
          if (!imageTags.isConnected) e.detail.shouldSwap = false;
        });
        window.htmx.ajax('GET', '/images/' + imageId + '/tags', {source: imageTags, target: '#image-tags', swap: 'outerHTML'});
      }
    }
  }
});

// showActionFlash colours only an error itself, so a partial run's line
// arrives already classed.
function jobDoneFlash(doneEl) {
  var text = escapeHTML(doneEl.title || '');
  return doneEl.classList.contains('job-partial') ? '<div class="flash flash-warn">' + text + '</div>' : text;
}

function scopeCount(scope, countEl, nounEl) {
  var n = scope === 'selection' ? pickedIDs.length : matchingTotal();
  if (countEl) countEl.textContent = n === null ? '…' : n;
  if (nounEl) {
    var suffix = n === 1 ? 'image' : 'images';
    nounEl.textContent = scope === 'selection' ? 'selected ' + suffix : suffix + ' in current search';
  }
  return n;
}

// From the URL, not the form, which may hold an unsubmitted query.
function searchScopeParts() {
  var params = new URLSearchParams(location.search);
  var sortEl = document.getElementById('search-sort');
  var orderEl = document.getElementById('search-order');
  var parts = ['q=' + encodeURIComponent(params.get('q') || ''),
               'sort=' + encodeURIComponent(params.get('sort') || (sortEl ? sortEl.value : 'newest')),
               'order=' + encodeURIComponent(params.get('order') || (orderEl ? orderEl.value : 'desc'))];
  // Without the seed, a job that numbers by position walks a different
  // shuffle than the one on screen.
  var seed = params.get('seed');
  if (seed) parts.push('seed=' + encodeURIComponent(seed));
  return parts;
}

// One comma-joined parameter: a selection built across pages can pass
// net/url's 10000-parameter cap, and the parser rejects the whole request.
function selectionScopeIds() {
  var ids = pickedIDs.slice();
  if (ids.length === 0) return null;
  return ['ids=' + encodeURIComponent(ids.join(','))];
}

function batchScopeParams(scope, flash) {
  if (scope === 'search') return searchScopeParts();
  var ids = selectionScopeIds();
  if (!ids) {
    setFlashText(flash, 'err', 'No images selected.');
    return null;
  }
  return ids;
}

function relayPlugin(btn) {
  var host = btn.closest('[data-scope]');
  if (!window.htmx || (!host && !pickedIDs.length)) return;
  var values = host ? Object.fromEntries(new URLSearchParams(host.dataset.scope)) : {ids: pickedIDs.join(',')};
  ['plugin', 'button', 'slot', 'handle'].forEach(function(key) {
    if (btn.dataset[key]) values[key] = btn.dataset[key];
  });
  if (btn.tagName === 'FORM') {
    new FormData(btn).forEach(function(v, key) { values[key] = v; });
    btn.classList.replace('typed', 'sent');
  }
  function send() { window.htmx.ajax('POST', '/internal/plugin/relay', {swap: 'none', values: values}).then(holdLinkedFlash); }
  if (btn.dataset.confirm) confirmPlugin(values.plugin, btn.dataset.confirm, btn.textContent.trim(), send);
  else send();
}

function confirmPlugin(name, question, label, send) {
  var dlg = document.getElementById('confirm-dialog');
  dlg.classList.add('plugin-confirm');
  dlg.addEventListener('close', function() { dlg.classList.remove('plugin-confirm'); }, {once: true});
  showConfirm(name, send, '', label, null, false, question);
}

// Only a relay the plugin took: a refused one leaves the boxes as they are.
document.body.addEventListener('plugin-relayed', function(e) {
  document.querySelectorAll('.plugin-form.sent').forEach(function(form) {
    if (form.dataset.handle === e.detail.handle) form.classList.remove('sent');
  });
  redrawPluginPanels(e.detail.plugin);
});

// What was typed and not taken yet: a redraw would drop it.
function fillingPluginForm(host) { return !!host.querySelector('.plugin-form:is(.typed, .sent)'); }

// A link takes longer to follow than a flash lasts: it stays until a click.
function holdLinkedFlash() {
  var slot = document.querySelector('[data-action-flash]');
  if (slot && slot.querySelector('.flash :is(a, [data-import-running])')) slot.dataset.token = '';
}
document.addEventListener('DOMContentLoaded', holdLinkedFlash);

var actionFlashSlots = [];
function sizeActionFlash() {
  var h = 0;
  actionFlashSlots.forEach(function(slot) { h = Math.max(h, slot.getBoundingClientRect().height); });
  document.documentElement.style.setProperty('--action-flash-h', h ? h + 6 + 'px' : '0px');
}
var actionFlashSize = window.ResizeObserver && new ResizeObserver(sizeActionFlash);
function watchActionFlash() {
  if (!actionFlashSize) return;
  var slots = Array.prototype.slice.call(document.querySelectorAll('[data-action-flash]'));
  if (slots.length === actionFlashSlots.length && slots.every(function(slot, i) { return slot === actionFlashSlots[i]; })) return;
  actionFlashSlots.forEach(function(slot) { actionFlashSize.unobserve(slot); });
  actionFlashSlots = slots;
  slots.forEach(function(slot) { actionFlashSize.observe(slot); });
  sizeActionFlash();
}
watchActionFlash();
document.body.addEventListener('htmx:afterSettle', watchActionFlash);

var pluginNotices = document.getElementById('plugin-notices');
if (pluginNotices) {
  new MutationObserver(function(changes) {
    changes.forEach(function(change) {
      change.addedNodes.forEach(function(n) {
        if (n.nodeType === 1 && n.matches('.plugin-notice.flash-info:not(:has(a))')) setTimeout(function() { n.remove(); }, 5000);
      });
    });
  }).observe(pluginNotices, {childList: true});
}

function redrawPluginPanels(name) {
  document.querySelectorAll('.plugin-panel-host').forEach(function(host) {
    if (name && host.dataset.plugin !== name || fillingPluginForm(host)) return;
    host.drawnSince = 0;
    window.htmx.trigger(host, 'redraw');
  });
}

// A page drawn while the plugin was starting, paused or down.
function wakePlugin(name) {
  document.querySelectorAll('.plugin-btn:disabled, .nav-plugin.plugin-off').forEach(function(el) {
    if (el.dataset.plugin !== name) return;
    if (el.disabled) { el.disabled = false; el.removeAttribute('title'); return; }
    el.classList.remove('plugin-off');
    el.title = 'from ' + name;
  });
  document.querySelectorAll('.plugin-panel-host:has(.plugin-off)').forEach(function(host) {
    if (host.dataset.plugin === name) window.htmx.trigger(host, 'redraw');
  });
}

// A page drawn while the plugin worked, which has gone off since.
function sleepPlugins(ready) {
  document.querySelectorAll('.plugin-btn[data-plugin]:not(:disabled), .nav-plugin:not(.plugin-off)').forEach(function(el) {
    var name = el.dataset.plugin;
    if (ready.indexOf(name) !== -1) return;
    if (el.matches('.nav-plugin')) el.classList.add('plugin-off');
    else el.disabled = true;
    el.title = name + ' is not available';
  });
}

var panelRefreshMs = 10 * 60 * 1000;

function armPluginPanel(host) {
  clearTimeout(host.refreshTimer);
  host.drawnSince = host.drawnSince || Date.now();
  var box = host.querySelector('[data-refresh]');
  var every = box ? Number(box.dataset.refresh) * 1000 : 0;
  if (!every) return;
  host.refreshTimer = setTimeout(function() {
    if (!host.isConnected || Date.now() - host.drawnSince >= panelRefreshMs) return;
    var r = host.getBoundingClientRect();
    var seen = !document.hidden && r.bottom > 0 && r.top < window.innerHeight && box.open !== false;
    if (seen && !fillingPluginForm(host)) window.htmx.trigger(host, 'redraw');
    else armPluginPanel(host);
  }, every);
}

function closedPluginPanels() {
  try { return JSON.parse(localStorage.getItem(appKey('plugin_panels_closed'))) || []; } catch (e) { return []; }
}
function foldPluginPanels(root) {
  var closed = closedPluginPanels();
  root.querySelectorAll('details[data-panel]').forEach(function(box) { box.open = closed.indexOf(box.dataset.panel) === -1; });
}
foldPluginPanels(document);
// The click, not toggle: a box drawn open fires that one too.
document.addEventListener('click', function(e) {
  var summary = e.target.closest('details[data-panel] > summary');
  if (!summary) return;
  var key = summary.parentNode.dataset.panel;
  var closed = closedPluginPanels().filter(function(k) { return k !== key; });
  if (summary.parentNode.open) closed.push(key);
  try { localStorage.setItem(appKey('plugin_panels_closed'), JSON.stringify(closed)); } catch (err) {}
});
document.addEventListener('input', function(e) {
  var form = e.target.closest('.plugin-form');
  if (form) form.classList.add('typed');
});
document.body.addEventListener('htmx:configRequest', function(e) {
  if (!e.target.matches('.plugin-panel-host')) return;
  new URLSearchParams(e.target.dataset.scope).forEach(function(v, key) { e.detail.parameters[key] = v; });
});
// Typed while the box was asked for.
document.body.addEventListener('htmx:beforeSwap', function(e) {
  if (!e.detail.target || !e.detail.target.matches('.plugin-panel-host') || !fillingPluginForm(e.detail.target)) return;
  e.detail.shouldSwap = false;
  armPluginPanel(e.detail.target);
});
document.body.addEventListener('htmx:afterSwap', function(e) {
  if (!e.detail.target || !e.detail.target.matches('.plugin-panel-host')) return;
  foldPluginPanels(e.detail.target);
  armPluginPanel(e.detail.target);
  if (!e.detail.target.querySelector('.plugin-off')) wakePlugin(e.detail.target.dataset.plugin);
});

// A plugin signals it is done by sending the frame to its {back_url}, off
// /plugins/.
function openPluginPage(btn) {
  var dlg = document.getElementById('plugin-open-dialog');
  var frame = document.getElementById('plugin-open-frame');
  if (!dlg || !frame) return;
  dlg.querySelector('.plugin-open-title').textContent = btn.dataset.plugin + ': ' + btn.textContent.trim();
  dlg.querySelector('.plugin-open-tab').href = btn.dataset.href;
  if (!frame.pluginWired) {
    frame.pluginWired = true;
    frame.addEventListener('load', pluginPageNavigated);
    // Escape closes the dialog without passing through Close.
    dlg.addEventListener('close', function() { frame.src = 'about:blank'; });
  }
  frame.src = btn.dataset.href;
  dlg.showModal();
}

function pluginPageNavigated(e) {
  var dlg = document.getElementById('plugin-open-dialog');
  if (!dlg || !dlg.open) return;
  var path;
  try {
    path = e.target.contentWindow.location.pathname;
  } catch (err) {
    return; // the plugin sent the browser off the app's origin entirely
  }
  if (path.indexOf('/plugins/') === 0) return;
  closePluginPage();
  window.location.reload();
}

function closePluginPage() {
  var dlg = document.getElementById('plugin-open-dialog');
  if (dlg && dlg.open) dlg.close();
}

// opts: requireMatches (refuse a search scope matching nothing),
// radio (re-checked as the default), clearIds (emptied on open),
// beforeShow, focusId.
function openBatchDialog(prefix, scope, opts) {
  opts = opts || {};
  // An escalated bar still opens dialogs with the selection scope;
  // flipping here lets each post the search.
  if (scope === 'selection' && selectAllMatching) scope = 'search';
  if (scope === 'selection' && pickedIDs.length === 0) return;
  var n = scopeCount(scope, document.getElementById(prefix + '-count'),
                     document.getElementById(prefix + '-noun'));
  if (opts.requireMatches && scope === 'search' && n === 0) return;
  document.getElementById(prefix + '-scope').value = scope;
  if (opts.radio) {
    var dflt = document.querySelector(opts.radio);
    if (dflt) dflt.checked = true;
  }
  (opts.clearIds || []).forEach(function(id) {
    var el = document.getElementById(id);
    if (!el) return;
    if (el.tagName === 'INPUT') el.value = ''; else el.innerHTML = '';
  });
  clearSlots(prefix + '-flash');
  var dlg = document.getElementById(prefix + '-dialog');
  if (opts.beforeShow) opts.beforeShow();
  dlg.showModal();
  var focusEl = opts.focusId ? document.getElementById(opts.focusId) : null;
  if (focusEl) focusEl.focus();
}

// A suggest still in its debounce at submit lands after the answer and paints
// over it; these inputs keep focus, so the focus check alone misses it.
function disarmSuggest(inputId) {
  var input = document.getElementById(inputId);
  if (input) input.dataset.suggestStale = '1';
}

function suggestDisarmed(input) {
  if (!input.dataset.suggestStale) return false;
  delete input.dataset.suggestStale;
  return true;
}

function openHxRewriteDialog(formId, attr, url, dialogId) {
  var form = document.getElementById(formId);
  form.setAttribute(attr, url);
  if (window.htmx) window.htmx.process(form);
  document.getElementById(dialogId).showModal();
}

function openNameDialog(ids, name, url) {
  document.getElementById(ids.src).textContent = name;
  clearSlots(ids.err);
  var input = document.getElementById(ids.input);
  input.value = name;
  openHxRewriteDialog(ids.form, 'hx-post', url, ids.dialog);
  input.focus();
  input.select();
}

function openRenameDialog(btn) {
  openNameDialog({src: 'rename-src-name', err: 'rename-error', input: 'rename-new-name',
                  form: 'rename-form', dialog: 'rename-dialog'},
                 btn.dataset.name, '/tags/' + btn.dataset.id + '/rename');
  // An alias cannot keep its old name as an alias: that would point an
  // alias at an alias, so the row is hidden or not rendered for one.
  var keep = document.getElementById('rename-keep-alias');
  if (keep) {
    keep.checked = false;
    document.getElementById('rename-keep-alias-row').hidden = btn.dataset.isAlias === '1';
  }
}

function confirmBatchSimple(prefix, endpoint, extraParams, failMsg, consumesScope) {
  var scope = document.getElementById(prefix + '-scope').value;
  var flashId = prefix + '-flash';
  var scoped = batchScopeParams(scope, document.getElementById(flashId));
  if (!scoped) return;
  clearSlots(flashId);
  var parts = ['scope=' + encodeURIComponent(scope)].concat(extraParams || [], scoped);
  postForm(endpoint, new URLSearchParams(parts.join('&')), {
    dialogId: prefix + '-dialog',
    flashId: flashId,
    failMsg: failMsg || 'Action failed.',
    onOK: function() {
      if (consumesScope) clearSelection();
      armGalleryReload();
    }
  });
}

function mirrorJobSummary(flashId) {
  var status = document.getElementById('job-status');
  if (!status || !status.parentNode) return;
  var startedAt = status.dataset.finishedAt || '';
  var obs = new MutationObserver(function() {
    var now = document.getElementById('job-status');
    if (!now || (now.dataset.finishedAt || '') === startedAt) return;
    var done = document.getElementById('job-done-msg');
    var failed = document.getElementById('job-error-msg');
    if (!done && !failed) return;
    obs.disconnect();
    var node = done || failed;
    setFlashText(document.getElementById(flashId), done ? 'ok' : 'err',
                 node.getAttribute('title') || node.textContent);
  });
  obs.observe(status.parentNode, {childList: true, subtree: true});
}

function dismissJobStatus() {
  _lastReloadedFinishedAt = '';
  _lastJobProcessed = -1;
  _lastChanges = -1;
  _jobAutoClearFinishedAt = '';
  if (_jobAutoClearTimer) { clearTimeout(_jobAutoClearTimer); _jobAutoClearTimer = null; }
  clearSlots('job-status');
  postForm('/internal/job/dismiss', null, {onOK: refreshJobStatus});
}

function cancelJobStatus() {
  postForm('/internal/job/cancel');
}
function cancelPluginTask(id) {
  postForm('/internal/plugin/task/' + id + '/cancel', {}, {okStatus: 204, onOK: refreshJobStatus});
}

// Label inputs list on an empty prefix on purpose, so they are not clearOnEmpty.
Object.assign(suggestPairs, {
  'search-suggest': {input: 'search-input', blurOnSubmit: true, clearOnEmpty: true},
  'tag-suggest-dropdown': {input: 'tag-input', clearOnEmpty: true},
  'batch-tag-suggest': {input: 'batch-tag-input', clearOnEmpty: true},
  'batch-strip-suggest': {input: 'batch-strip-input', clearOnEmpty: true},
  'batch-collection-suggest': {input: 'batch-collection-input'},
  'collection-suggest': {input: 'collection-name-input'},
  'collection-rename-suggest': {input: 'collection-rename-input'},
  'alias-create-suggest': {input: 'alias-create-canon', clearOnEmpty: true},
  'batch-alias-suggest': {input: 'batch-alias-canon', clearOnEmpty: true},
  'batch-imply-suggest': {input: 'batch-imply-target', clearOnEmpty: true},
  'tag-create-suggest': {input: 'tag-create-name', clearOnEmpty: true},
  'tag-reject-suggest': {input: 'tag-reject-name', clearOnEmpty: true},
  'detail-alias-suggest': {input: 'detail-alias-canon', clearOnEmpty: true},
  'implication-add-suggest': {input: 'implication-add-input', clearOnEmpty: true},
  'implied-by-add-suggest': {input: 'implied-by-add-input', clearOnEmpty: true},
});

function mergeChoiceItem(name, value, checked, decorate) {
  var li = document.createElement('li');
  li.className = 'merge-dup-choice';
  var label = document.createElement('label');
  var radio = document.createElement('input');
  radio.type = 'radio';
  radio.name = name;
  radio.value = value;
  radio.checked = checked;
  label.appendChild(radio);
  decorate(label);
  li.appendChild(label);
  return li;
}


var _initialTagIDs = null;
var _addedTagOrder = [];

function captureInitialTags() {
  if (_initialTagIDs !== null) return;
  _initialTagIDs = new Set();
  sidebarTagRows().forEach(function(li) { _initialTagIDs.add(li.dataset.tagId); });
}

// Only rows with the user's attribution are this session's adds; the
// others join the baseline.
function separateNewTags() {
  var added = document.querySelector('.tag-list-added');
  if (!added) return;
  if (_initialTagIDs === null) { captureInitialTags(); }

  var rowsById = {};
  sidebarTagRows().forEach(function(li) {
    var id = li.dataset.tagId;
    if (_initialTagIDs.has(id)) return;
    if (li.dataset.source !== 'user') { _initialTagIDs.add(id); return; }
    rowsById[id] = li;
    if (_addedTagOrder.indexOf(id) === -1) _addedTagOrder.push(id);
  });
  _addedTagOrder = _addedTagOrder.filter(function(id) { return rowsById[id] !== undefined; });

  added.innerHTML = '';
  _addedTagOrder.forEach(function(id) { added.appendChild(justAddedChip(rowsById[id])); });

  var title = document.querySelector('.tag-list-added-title');
  if (title) title.hidden = _addedTagOrder.length === 0;
}

// Its x clicks the sidebar row's own button, which carries the
// server-rendered htmx wiring.
function justAddedChip(row) {
  var link = row.querySelector('.tag-link');
  var li = document.createElement('li');
  li.className = 'tag-item';
  li.dataset.tagId = row.dataset.tagId;
  if (link) li.style.color = link.style.color;
  var a = document.createElement('a');
  a.className = 'tag-chip-name';
  a.href = link ? link.getAttribute('href') : '#';
  a.textContent = link ? link.textContent.trim() : '';
  li.appendChild(a);
  var rm = document.createElement('button');
  rm.type = 'button';
  rm.className = 'tag-remove-btn';
  rm.title = 'Remove tag';
  rm.textContent = '×';
  rm.onclick = function() {
    var btn = row.querySelector('.tag-entry-remove');
    if (btn) btn.click();
  };
  li.appendChild(rm);
  return li;
}

// The swap drops .focused; put it back one row above the removed tag,
// from the index Enter stashed.
document.body.addEventListener('htmx:afterSettle', function(e) {
  var el = e.detail ? e.detail.elt : null;
  if (!el || (el.id !== 'image-tags' && el.id !== 'sidebar-inner')) return;
  separateNewTags();
  if (!document.body.classList.contains('tag-focus')) return;
  var stash = document.body.dataset.tagFocusIdx;
  delete document.body.dataset.tagFocusIdx;
  if (focusedTagRow()) return;
  var items = tagFocusRows();
  if (items.length === 0) {
    document.body.classList.remove('tag-focus');
    return;
  }
  var at = stash === undefined ? 0 : Math.min(Math.max(0, parseInt(stash, 10) - 1), items.length - 1);
  items[at].classList.add('focused');
  items[at].scrollIntoView({block: 'nearest'});
});

document.addEventListener('DOMContentLoaded', function() {
  if (document.getElementById('image-tags')) captureInitialTags();
});

// The upload form's folder, carried over the grid's swaps, which redraw the
// form: the refresh after an upload, a page change. It is read as the swap
// begins, so a folder typed, picked or emptied since is the one kept.
var _inboxUploadFolder = '';
document.addEventListener('htmx:beforeSwap', function(e) {
  var field = document.getElementById('upload-folder-input');
  if (field && e.detail.target && e.detail.target.contains(field)) _inboxUploadFolder = field.value.trim();
});

function humanBytes(n) {
  var units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'], i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return n.toFixed(i ? 1 : 0) + ' ' + units[i];
}

function initInboxUpload() {
  var dz = document.getElementById('inbox-upload-drop');
  var input = document.getElementById('inbox-upload-file-input');
  var list = document.getElementById('inbox-upload-file-list');
  var pickBtn = document.getElementById('inbox-upload-pick-btn');
  var form = document.getElementById('inbox-upload-form');
  var submitBtn = document.getElementById('inbox-upload-submit-btn');
  var resetBtn = document.getElementById('inbox-upload-reset-btn');
  var result = document.getElementById('inbox-upload-result');
  // A property: a Back's snapshot would keep a data- flag, not the listeners.
  if (!dz || !input || !list || !form || dz.inboxWired) return;
  dz.inboxWired = true;
  var folderPicker = document.getElementById('upload-folder');
  if (folderPicker && _inboxUploadFolder) folderPick(folderPicker, _inboxUploadFolder);

  // The file picker replaces input.files on every change, so picks
  // accumulate here and are copied back.
  var _pending = new DataTransfer();

  function renderList() {
    list.innerHTML = '';
    var files = _pending.files;
    for (var i = 0; i < files.length; i++) {
      var li = document.createElement('li');
      li.textContent = files[i].name + ' (' + humanBytes(files[i].size) + ')';
      list.appendChild(li);
    }
    input.files = _pending.files;
    var empty = files.length === 0;
    if (submitBtn) submitBtn.disabled = empty;
    // A folder kept from the last upload is something to clear too.
    if (resetBtn) resetBtn.disabled = empty && !_inboxUploadFolder;
  }

  function appendFiles(incoming) {
    for (var i = 0; i < incoming.length; i++) _pending.items.add(incoming[i]);
    renderList();
  }

  function clearPending() {
    _pending = new DataTransfer();
    renderList();
    if (result) result.innerHTML = '';
  }

  input.addEventListener('change', function() {
    if (input.files && input.files.length) appendFiles(input.files);
  });
  if (pickBtn) {
    pickBtn.addEventListener('click', function(e) { e.preventDefault(); input.click(); });
  }
  if (resetBtn) {
    resetBtn.addEventListener('click', function(e) {
      e.preventDefault();
      _inboxUploadFolder = '';
      if (folderPicker) folderPick(folderPicker, '');
      clearPending();
    });
  }
  renderList();

  dz.takeFiles = appendFiles;

  // htmx:xhr:progress fires for the response download too; the latch
  // keeps its events from rewinding the counter.
  var uploadDone = false;
  form.addEventListener('htmx:beforeRequest', function(e) {
    // The picker's own requests bubble up here too.
    if (e.target !== e.currentTarget) return;
    uploadDone = false;
    var total = Array.from(_pending.files).reduce(function(n, f) { return n + f.size; }, 0);
    var max = Number(form.dataset.maxBytes);
    if (max && total > max) {
      e.preventDefault();
      setFlashText(result, 'err', 'These files come to ' + humanBytes(total) + ' and one upload takes ' + humanBytes(max) + ' at most. Nothing was sent: upload them in smaller groups.');
      return;
    }
    if (submitBtn) submitBtn.disabled = true;
    if (result) result.innerHTML = '<div class="field-hint">Uploading...</div>';
  });
  form.addEventListener('htmx:xhr:progress', function(e) {
    if (e.target !== e.currentTarget || uploadDone || !result || !e.detail || !e.detail.lengthComputable || !e.detail.total) return;
    var pct = Math.round((e.detail.loaded / e.detail.total) * 100);
    if (pct >= 100) {
      uploadDone = true;
      result.innerHTML = '<div class="field-hint">Processing...</div>';
      return;
    }
    result.innerHTML = '<div class="field-hint">Uploading... ' + pct + '%</div>';
  });
  form.addEventListener('htmx:afterRequest', function(e) {
    if (e.target !== e.currentTarget) return;
    if (submitBtn) submitBtn.disabled = false;
    if (!e.detail.successful) {
      if (result && !result.querySelector('.flash')) setFlashText(result, 'err', 'Upload failed: nothing was uploaded.');
      return;
    }
    // The result slot sits inside #gallery-grid, which the refresh below
    // replaces.
    if (result && result.querySelector('.flash-err')) return;
    if (result && result.innerHTML.trim() !== '') showActionFlash(result.innerHTML, 'ok');
    clearPending();
    refreshGalleryGrid();
  });
}

document.addEventListener('DOMContentLoaded', initInboxUpload);

// A file is taken anywhere in the page: beside the box the browser would open it.
['dragenter', 'dragover', 'dragleave', 'drop'].forEach(function(ev) {
  document.addEventListener(ev, function(e) {
    var dz = document.getElementById('inbox-upload-drop');
    if (!dz || !dz.takeFiles || !document.getElementById('content').contains(e.target)) return;
    if (!e.dataTransfer || !Array.from(e.dataTransfer.types).includes('Files')) return;
    e.preventDefault();
    dz.classList.toggle('drag-over', ev === 'dragenter' || ev === 'dragover');
    if (ev !== 'drop') return;
    dz.takeFiles(e.dataTransfer.files);
    dz.scrollIntoView({block: 'nearest'});
  });
});

function mergeCategoryCollision(tagID, catID) {
  showConfirm('Merge this tag into the existing one?', function() {
    postForm('/tags/' + tagID + '/category', {category_id: String(catID), merge: '1'}, {
      method: 'PATCH',
      flashId: 'tag-flash',
      catchMsg: 'Merge request failed.',
      onOK: function() {
        stashActionFlash('Merged into the existing tag.', 'ok');
        window.location.reload();
      },
      // The body is unescaped plain text, and tag names may hold < and >.
      onErr: function(t) { setFlashText(document.getElementById('tag-flash'), 'err', t || 'Merge failed.'); }
    });
  }, 'Its images and implications move onto the existing tag, and its name keeps working as an alias. This cannot be undone.', 'Merge');
}

function mergeRenameCollision(btn) {
  var target = btn.textContent.replace(/^Merge into /, '');
  showConfirm('Merge this tag into ' + target + '?', function() {
    postForm('/tags/batch-alias', {ids: btn.dataset.id, canonical_id: '#' + btn.dataset.target}, {
      dialogId: 'rename-dialog',
      flashId: 'rename-error',
      okStatus: 202,
      failMsg: 'Merge failed.',
      catchMsg: 'Merge request failed.',
      onOK: function() { armGalleryReload(); }
    });
  }, 'Its images and implications move onto ' + target + ', and its name keeps working as an alias. This cannot be undone.', 'Merge');
}

function dropAliasAndRename(btn) {
  postForm('/tags/' + btn.dataset.alias, {}, {
    method: 'DELETE',
    flashId: 'rename-error',
    catchMsg: 'Request failed.',
    onOK: function() { document.getElementById('rename-form').requestSubmit(); }
  });
}

var removingTags = 'removing tags, aliases or implications';

// The removal runs whatever comes of the save. A refusal is kept too for the
// page the removal may open.
document.body.addEventListener('confirm-mute', function(e) {
  postForm('/settings/interface/skip-confirm-remove-tags', null, {
    onOK: function() {
      document.body.dataset.confirmMuted = [document.body.dataset.confirmMuted, e.detail.what].filter(Boolean).join('|');
      var box = document.querySelector('input[name="skip_confirm_remove_tags"]');
      if (box) box.checked = box.defaultChecked = true;
      e.detail.run();
    },
    onErr: function(t) {
      var text = 'Could not save "Don\'t ask again": ' + t.trim();
      showPageNotice(text);
      writeStash(appKey('page_notice'), {text: text});
      e.detail.run();
    },
    onDone: e.detail.run,
    catchMsg: 'the server did not answer.'
  });
});

document.addEventListener('DOMContentLoaded', function() {
  var stash = readStash(appKey('page_notice'), stashStalenessMs, true);
  if (stash) showPageNotice(stash.text);
});

function deleteTagFlow(btn, tagID, onSuccess) {
  var name = btn.dataset.name;
  var isRating = btn.dataset.category === 'rating';
  var msg = isRating
    ? 'Remove the rating "' + name + '" from every image?'
    : 'Delete tag "' + name + '" and remove it from every image?';
  var danger = isRating
    ? 'The rating itself stays and can be added again later.'
    : 'This cannot be undone.';
  var alt = null;
  // An alias follows its target, so only the target can be rejected.
  if (!isRating && !btn.dataset.rejected && !btn.dataset.alias) {
    danger += ' Delete and reject also keeps it off until you un-reject it.';
    alt = {label: 'Delete and reject', run: function() { rejectTagFlow(btn, tagID, onSuccess); }};
  }
  showConfirm(msg, function() {
    postTagFlow(btn, '/tags/' + tagID, 'DELETE', 'Delete', (isRating ? 'Clearing' : 'Deleting') + ' "' + name + '"…',
      isRating ? 'Cleared "' + name + '" from every image.' : 'Tag "' + name + '" deleted.', onSuccess);
  }, danger, isRating ? 'Clear' : 'Delete', alt, undefined, undefined, removingTags);
}

function rejectTagFlow(btn, tagID, onSuccess) {
  var name = btn.dataset.name;
  postTagFlow(btn, '/tags/' + tagID + '/reject', 'POST', 'Reject', 'Rejecting "' + name + '"…', 'Rejected "' + name + '".', onSuccess);
}

function postTagFlow(btn, url, method, verb, doing, done, onSuccess) {
  btn.disabled = true;
  var el = document.getElementById('tag-flash');
  setFlashText(el, 'warn', doing);
  postForm(url, null, {
    method: method,
    catchMsg: verb + ' request failed.',
    onDone: function() {
      btn.disabled = false;
      el.textContent = '';
    },
    onOK: function() {
      // A raw fetch does not process HX-Trigger, so the flash is
      // stashed by hand.
      stashActionFlash(escapeHTML(done), 'ok');
      onSuccess();
    },
    onErr: function(t) {
      btn.disabled = false;
      setFlashText(el, 'err', t || verb + ' failed.');
    }
  });
}
