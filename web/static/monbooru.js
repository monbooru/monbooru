var readerZoom = null;

// The footer lists the ceilings low to high, so +1 is more permissive.
function cycleRatingCeiling(delta) {
  var active = document.querySelector('.footer-rating-active');
  if (!active) return false;
  var siblings = active.parentNode.parentNode.querySelectorAll('.footer-rating-active, .footer-rating-link');
  var ordered = Array.prototype.slice.call(siblings);
  var idx = ordered.indexOf(active);
  var next = idx + delta;
  if (next < 0 || next >= ordered.length) return false;
  var target = ordered[next];
  target.closest('form').requestSubmit();
  return true;
}

function handlePagesGridKey(e) {
  var page = document.getElementById('pages-grid-page');
  if (!page || chorded(e)) return false;
  if (e.target.tagName.toLowerCase() === 'input' || e.target.isContentEditable) return false;
  if (document.querySelector('dialog[open]')) return false;
  var cells = Array.from(page.querySelectorAll('.manga-page-cell'));
  if (cells.length === 0) return false;
  var step = { ArrowRight: [1, 0], ArrowLeft: [-1, 0], ArrowDown: [0, 1], ArrowUp: [0, -1] }[e.key];
  if (step) {
    e.preventDefault(); moveGridCursor(step[0], step[1], cells); return true;
  }
  switch (e.key) {
    case 'Home':
      e.preventDefault(); jumpGridCursor('first', cells); return true;
    case 'End':
      e.preventDefault(); jumpGridCursor('last', cells); return true;
    case 'Enter':
    case 'o':
      if (e.target.closest('a, button')) return false;
      var link = page.querySelector('.manga-page-cell.focused a');
      if (link && link.href) { window.location.href = link.href; return true; }
      return false;
  }
  return false;
}

// The grid's mark, for a picture the browser cannot draw.
function noPreview() {
  var mark = document.createElement('div');
  mark.className = 'no-preview';
  mark.textContent = 'preview unavailable';
  return mark;
}

// A damaged file can load and draw nothing, an empty box of one colour. So is
// a plain picture, which has a thumbnail: ask only where there is none.
function drawsNothing(img) {
  var canvas = document.createElement('canvas'), ctx = canvas.getContext('2d');
  canvas.width = canvas.height = 8;
  ctx.drawImage(img, 0, 0, 8, 8);
  return ctx.getImageData(0, 0, 8, 8).data.every(function (v, i, all) { return v === all[i % 4]; });
}

document.addEventListener('DOMContentLoaded', function () {
  var img = document.querySelector('.detail-img');
  if (!img) return;
  function check() {
    if (!img.complete || img.hidden) return;
    if (img.naturalWidth && !(img.dataset.noPreview && drawsNothing(img))) return;
    img.hidden = true;
    img.after(noPreview());
  }
  img.addEventListener('load', check);
  img.addEventListener('error', check);
  check();
});

function pinchOf(points) {
  var p = Object.values(points);
  return {
    x: (p[0].x + p[1].x) / 2, y: (p[0].y + p[1].y) / 2,
    dist: Math.hypot(p[0].x - p[1].x, p[0].y - p[1].y),
  };
}

// A 100px wheel notch is about 1.2x; deltaMode 1 counts lines.
function wheelZoomFactor(e) {
  var dy = e.deltaMode === 1 ? e.deltaY * 33 : e.deltaY;
  return Math.exp(-dy * 0.0018);
}

function zoomer(stage, opts) {
  var img = null;
  var scale = 1, tx = 0, ty = 0;
  var pressed = false, panning = false, px0 = 0, py0 = 0, tx0 = 0, ty0 = 0;
  // Past 4px (16 squared) a press is a pan, and its release is not a click.
  var pressMoved = false;
  var points = {}, pinch = null;

  function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }
  function naturalSize() { return img ? { w: img.naturalWidth || img.videoWidth || 0, h: img.naturalHeight || img.videoHeight || 0 } : { w: 0, h: 0 }; }
  // object-fit: contain letterboxes the image inside the element, so the
  // painted rect is computed; the letterbox is not "on the image".
  function contentRect() {
    var r = img.getBoundingClientRect();
    if (!r.width || !r.height) return null;
    var n = naturalSize(), iw = n.w, ih = n.h;
    if (!iw || !ih) return r;
    var ia = iw / ih, ba = r.width / r.height;
    var w, h;
    if (ia > ba) { w = r.width; h = r.width / ia; }
    else { h = r.height; w = r.height * ia; }
    var left = r.left + (r.width - w) / 2;
    var top = r.top + (r.height - h) / 2;
    return { left: left, top: top, right: left + w, bottom: top + h, width: w, height: h };
  }
  // scale multiplies the CSS fit, so 1:1 is read back off the painted box
  // rather than assumed to be 1.
  function oneToOneScale() {
    var n = naturalSize();
    if (!n.w) return 0;
    var r = contentRect();
    if (!r || !r.width) return 0;
    return n.w * scale / r.width;
  }
  // 1:1 on an image smaller than the stage sits below 0.5, and the floor
  // must not rule it out.
  function minScale() {
    var one = oneToOneScale();
    return one > 0 ? Math.min(0.5, one) : 0.5;
  }
  function atFit() { return Math.abs(scale - 1) < 0.01; }
  function apply() {
    if (img) img.style.transform = 'translate(' + tx + 'px,' + ty + 'px) scale(' + scale + ')';
    if (opts.label) {
      // Against the image's own pixels, not the fit: on a small image the
      // fit is already an upscale.
      var one = oneToOneScale();
      opts.label.textContent = img ? Math.round((one > 0 ? scale / one : scale) * 100) + '%' : '';
    }
    if (opts.onChange) opts.onChange();
  }
  function reset() { scale = 1; tx = 0; ty = 0; apply(); }
  function zoomAt(cx, cy, factor) {
    var ns = clamp(scale * factor, minScale(), 4);
    var k = ns / scale;
    tx = cx - k * (cx - tx);
    ty = cy - k * (cy - ty);
    scale = ns;
    apply();
  }
  function oneToOne() {
    var one = oneToOneScale();
    if (one <= 0) return;
    var ns = clamp(one, minScale(), 4);
    var k = ns / scale;
    tx = k * tx; ty = k * ty;
    scale = ns;
    apply();
  }
  function fromCenter(x, y) {
    var sr = stage.getBoundingClientRect();
    return { x: x - (sr.left + sr.width / 2), y: y - (sr.top + sr.height / 2) };
  }
  function startPan(x, y) {
    panning = true;
    px0 = x; py0 = y;
    tx0 = tx; ty0 = ty;
    stage.classList.add('grabbing');
  }
  function onPointerEnd(e) {
    if (!points[e.pointerId]) return;
    delete points[e.pointerId];
    if (pinch) {
      pinch = null;
      // Two fingers never keep their distance exactly.
      var fits = Math.abs(scale - 1) < 0.05;
      if (fits) reset();
      var rest = Object.values(points);
      if (rest.length === 1) { if (!fits) startPan(rest[0].x, rest[0].y); pressed = true; pressMoved = true; }
      else { panning = false; stage.classList.remove('grabbing'); }
      return;
    }
    if (!pressed) return;
    pressed = false;
    panning = false;
    stage.classList.remove('grabbing');
    // Only a release off the image counts as outside: the first click of
    // a dblclick on it must not.
    if (pressMoved || !opts.onOutside || e.type === 'pointercancel') return;
    var r = contentRect();
    if (!r || e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) opts.onOutside(e);
  }
  stage.addEventListener('wheel', function (e) {
    if (!img) return;
    e.preventDefault();
    if (!e.deltaY) return;
    var c = fromCenter(e.clientX, e.clientY);
    zoomAt(c.x, c.y, wheelZoomFactor(e));
  }, { passive: false });
  stage.addEventListener('pointerdown', function (e) {
    if (e.button !== 0 || !img) return;
    var side = e.target.closest('.reader-side');
    if (e.target.closest('a, button') && !(side && e.pointerType === 'touch')) return;
    if (!side) stage.setPointerCapture(e.pointerId);
    points[e.pointerId] = { x: e.clientX, y: e.clientY };
    if (Object.keys(points).length === 2) {
      pinch = pinchOf(points);
      pressed = false;
      panning = false;
      return;
    }
    pressed = true;
    pressMoved = false;
    px0 = e.clientX; py0 = e.clientY;
    // Where a swipe turns the page, a finger at fit is left to it.
    if (e.pointerType !== 'touch' || !atFit()) startPan(e.clientX, e.clientY);
  });
  stage.addEventListener('pointermove', function (e) {
    if (!points[e.pointerId]) return;
    points[e.pointerId] = { x: e.clientX, y: e.clientY };
    if (pinch) {
      var now = pinchOf(points);
      var c = fromCenter(now.x, now.y);
      tx += now.x - pinch.x;
      ty += now.y - pinch.y;
      zoomAt(c.x, c.y, now.dist / pinch.dist);
      pinch = now;
      return;
    }
    if (!pressed) return;
    var dx = e.clientX - px0, dy = e.clientY - py0;
    if (dx * dx + dy * dy > 16) pressMoved = true;
    if (!panning) return;
    tx = tx0 + dx;
    ty = ty0 + dy;
    apply();
  });
  stage.addEventListener('pointerup', onPointerEnd);
  stage.addEventListener('pointercancel', onPointerEnd);
  stage.addEventListener('dblclick', function (e) {
    if (!img || e.target.closest('a, button')) return;
    if (atFit()) oneToOne(); else reset();
  });
  return {
    atFit: atFit,
    fit: function () { if (img) reset(); },
    oneToOne: function () { if (img) oneToOne(); },
    attach: function (el) {
      if (img) img.style.transform = '';
      // The readout needs the natural size, which a src set just now has not brought yet.
      if (el) el.addEventListener(el.tagName === 'VIDEO' ? 'loadedmetadata' : 'load', apply, { once: true });
      img = el;
      points = {};
      pinch = null;
      pressed = false;
      reset();
    },
    // Another rendering of the same picture: both fill the same box, so the
    // scale and the offset hold.
    swap: function (el) {
      if (!img || img === el) return;
      img.hidden = true;
      el.hidden = false;
      img.style.transform = '';
      img = el;
      apply();
    },
    handleKey: function (e) {
      if (!img) return false;
      switch (e.key) {
        case '+': case '=': zoomAt(0, 0, 1.2); break;
        case '-': zoomAt(0, 0, 1 / 1.2); break;
        case '0': reset(); break;
        case '1': oneToOne(); break;
        default: return false;
      }
      e.preventDefault();
      return true;
    },
  };
}

function barHidden() {
  try { return localStorage.getItem('monbooru_bar_hidden') === '1'; } catch (e) { return false; }
}

function toggleBar(host) {
  var hidden = host.classList.toggle('bar-hidden');
  try { localStorage.setItem('monbooru_bar_hidden', hidden ? '1' : '0'); } catch (e) {}
}

var viewer = (function () {
  var durations = [2, 3, 5, 10, 15, 30], opacities = [100, 95, 90, 80, 70, 60, 50];
  var dlg = null, slots = [], message = null, position = null, menu = null, menuPress = false, progress = null, track = null, openLink = null, zoom = null, documentBound = false;
  var ids = [], videos = new Set(), silent = new Set();
  var index = -1, current = null, visibleSlot = 0, prepared = null;
  var playing = true, muted = true, looping = false, volume = 5;
  var durationMs = 5000, remainingMs = 0, startedAt = null;
  var displayEpoch = 0, preloadEpoch = 0;
  var autoTimer = null, skipTimer = null, progressTimer = null;
  var leavingFullscreen = false, restacks = 0;
  var detailStart = 0, detailBack = '', runEpoch = 0, afterShow = null, stalled = false;
  var actions = {
    first: function () { go(-ids.length); },
    previous: function () { go(-1); },
    next: function () { go(1); },
    last: function () { go(ids.length); },
    show: function () { if (button('show').disabled) return; if (playing) pause(); else resume(); },
    play: function () { var v = currentVideo(); if (!v) return; if (v.paused) playOrWait(v); else v.pause(); },
    space: function () { actions[currentVideo() ? 'play' : 'show'](); },
    restart: restart,
    loop: toggleLoop,
    mute: toggleMuted,
    louder: function () { setVolume(volume + 1); if (muted) toggleMuted(); },
    quieter: function () { setVolume(volume - 1); },
    fullscreen: toggleFullscreen,
    bar: function () { closeMenu(); toggleBar(dlg); },
    menu: function () { if (menu.hidden) openMenu(); else closeMenu(); },
    exit: leave,
  };
  var keys = { ' ': 'space', s: 'show', ArrowLeft: 'previous', ArrowRight: 'next', Home: 'first', End: 'last', r: 'restart', l: 'loop', m: 'mute', f: 'fullscreen', b: 'bar', ArrowUp: 'louder', ArrowDown: 'quieter' };

  function readPref(key, def, allowed) {
    var v = def;
    try { v = parseInt(localStorage.getItem(key) || String(def), 10); } catch (e) {}
    return allowed.indexOf(v) >= 0 ? v : def;
  }
  function setVolume(level) {
    volume = Math.max(1, Math.min(5, level));
    try { localStorage.setItem('monbooru_viewer_volume', String(volume)); } catch (e) {}
    var v = currentVideo();
    if (v) v.volume = volume / 5;
    var meter = document.getElementById('viewer-volume');
    Array.from(meter.children).forEach(function (block, i) { block.classList.toggle('on', i < volume); });
    meter.setAttribute('aria-valuenow', String(volume));
  }
  function press(ramp, attr, value) {
    ramp.querySelectorAll('[data-' + attr + ']').forEach(function (b) { b.setAttribute('aria-pressed', String(b.dataset[attr] === String(value))); });
  }
  function setOpacity(percent) {
    press(document.getElementById('viewer-opacity'), 'opacity', percent);
    dlg.style.setProperty('--viewer-opacity', percent + '%');
  }
  function setDuration(seconds) {
    durationMs = seconds * 1000;
    press(document.getElementById('viewer-duration'), 'duration', seconds);
  }
  function openMenu() {
    menu.hidden = false;
    button('menu').setAttribute('aria-expanded', 'true');
  }
  function closeMenu() {
    if (!menu || menu.hidden) return;
    menu.hidden = true;
    button('menu').setAttribute('aria-expanded', 'false');
  }

  function itemAt(i) {
    var id = ids[i], video = videos.has(id);
    return { id: id, video: video, silent: silent.has(id), src: '/images/' + id + (video ? '/file' : '/view') };
  }
  function setMessage(text) { message.textContent = text; }
  function say(text) {
    var was = message.textContent;
    setMessage(text);
    setTimeout(function () { if (message.textContent === text) setMessage(was === text ? '' : was); }, 3000);
  }
  function button(action) { return dlg.querySelector('[data-viewer="' + action + '"]'); }
  function currentVideo() { return current && current.video ? slots[visibleSlot].querySelector('video') : null; }

  function clearSlot(slot) {
    var v = slot.querySelector('video');
    if (v) { v.pause(); v.removeAttribute('src'); v.load(); }
    slot.replaceChildren();
    slot.classList.remove('active');
  }
  function prepareMedia(slot, item) {
    clearSlot(slot);
    return new Promise(function (resolve, reject) {
      var media = document.createElement(item.video ? 'video' : 'img');
      var settled = false;
      var timeout = setTimeout(function () { finish('#' + item.id + ' took too long to load.'); }, 12000);
      function finish(err) {
        if (settled) return;
        settled = true;
        clearTimeout(timeout);
        media.onload = media.onloadeddata = media.onerror = null;
        if (err) reject(new Error(err)); else resolve(media);
      }
      function mark() {
        if (settled || media.parentNode !== slot) return;
        media = noPreview();
        slot.replaceChildren(media);
        finish();
      }
      function failed() { finish('Could not load #' + item.id + '.'); }
      function drawn() { thumbed.then(function (has) { if (!has && drawsNothing(media)) mark(); else finish(); }); }
      media.onerror = failed;
      if (item.video) {
        media.preload = 'auto';
        media.muted = true;
        media.playsInline = true;
        media.onloadeddata = function () { finish(); };
      } else {
        var thumbed = fetch('/thumbnails/' + activeGallery() + '/' + item.id + '.jpg', { method: 'HEAD' }).then(function (r) { return r.status === 200; }, function () { return true; });
        media.alt = '';
        media.onload = function () { media.decode().then(drawn, drawn); };
        // A file that is there and does not load is one the browser cannot draw.
        media.onerror = function () {
          fetch(item.src, { method: 'HEAD' }).then(function (r) { if (r.ok) mark(); else failed(); }, failed);
        };
      }
      slot.appendChild(media);
      media.src = item.src;
    });
  }

  // A copy of the image on screen that a plugin makes. Each button holds the
  // run of its request; a run that was dropped shows nothing, however late its
  // answer comes.
  var original = null, onScreen = null;
  function variantButtons() { return Array.from(dlg.querySelectorAll('.viewer-variant')); }
  function variantKey(b) { return 'monbooru_variant_' + b.dataset.variant; }
  function variantMode(b) {
    var mode = '';
    try { mode = localStorage.getItem(variantKey(b)); } catch (e) {}
    return mode === 'off' || mode === 'shown' ? mode : 'click';
  }
  function variantURL(b, id) {
    return '/internal/plugins/' + b.dataset.pluginName + '/variant?' + new URLSearchParams({ slot: b.dataset.slot, gallery: activeGallery(), ids: id });
  }
  function drawVariant(b, text, title) {
    b.textContent = b.dataset.label + (text ? ' ' + text : '');
    b.title = title;
  }
  function askVariant(b) {
    var run = b.run = { id: current.id, ctrl: new AbortController(), busy: true };
    function live() { return b.run === run; }
    function ended(text, title, off) {
      run.busy = false;
      b.disabled = !!off;
      drawVariant(b, text, title);
    }
    drawVariant(b, '...', 'waiting, click to stop');
    (function ask() {
      fetch(variantURL(b, run.id), { signal: run.ctrl.signal, headers: { Accept: 'image/*' } }).then(function (res) {
        if (!live()) return null;
        if (res.status === 202) {
          return res.json().then(function (d) {
            if (!live()) return;
            drawVariant(b, Math.round(d.progress * 100) + '%', 'making the copy, click to stop');
            run.timer = setTimeout(ask, 1000);
          });
        }
        if (res.status === 204) return ended('', 'no copy of this image', true);
        if (!res.ok) return res.text().then(function (t) { if (live()) ended('failed', t.trim() + ', click to try again'); });
        return res.blob().then(function (blob) {
          var el = document.createElement('img');
          run.url = URL.createObjectURL(blob);
          el.alt = '';
          el.src = run.url;
          return el.decode().then(function () {
            if (!live()) { URL.revokeObjectURL(run.url); return; }
            run.el = el;
            el.hidden = true;
            original.parentNode.appendChild(el);
            if (onScreen === original) flip(b);
            ended('', variantTitle(b));
          }, function () {
            URL.revokeObjectURL(run.url);
            if (live()) ended('failed', 'the copy does not read, click to try again');
          });
        });
      }).catch(function () { if (live()) ended('failed', 'no answer, click to try again'); });
    })();
  }
  function variantTitle(b) {
    return 'click or u to show the ' + (b.run.el === onScreen ? 'original' : b.dataset.label + ' copy');
  }
  function flip(b) {
    onScreen = onScreen === b.run.el ? original : b.run.el;
    zoom.swap(onScreen);
    variantButtons().forEach(function (o) {
      var made = !!o.run && !!o.run.el;
      o.setAttribute('aria-pressed', String(made && o.run.el === onScreen));
      if (made && !o.run.busy) o.title = variantTitle(o);
    });
  }
  // The plugin hears of a wait that ends before its copy.
  function dropVariant(b) {
    var run = b.run;
    b.run = null;
    b.setAttribute('aria-pressed', 'false');
    b.disabled = false;
    drawVariant(b, '', 'click to make the ' + b.dataset.label + ' copy');
    if (!run) return;
    clearTimeout(run.timer);
    run.ctrl.abort();
    if (run.el) { if (onScreen === run.el) { onScreen = original; zoom.swap(original); } run.el.remove(); }
    if (run.url) URL.revokeObjectURL(run.url);
    if (run.busy) fetch(variantURL(b, run.id), { method: 'DELETE', headers: pageHeaders(), keepalive: true }).catch(function () {});
  }
  function leaveVariants() {
    variantButtons().forEach(dropVariant);
    original = onScreen = null;
  }
  function enterVariants(media) {
    original = onScreen = media;
    variantButtons().forEach(function (b) {
      var mode = variantMode(b);
      b.hidden = mode === 'off';
      b.disabled = current.video;
      if (mode === 'shown' && !current.video) askVariant(b);
    });
  }
  function clickVariant(b) {
    if (!current || current.video) return;
    if (b.run && b.run.el) flip(b);
    else if (b.run && b.run.busy) dropVariant(b);
    else askVariant(b);
  }
  function setVariantMode(b, mode) {
    try { localStorage.setItem(variantKey(b), mode); } catch (e) {}
    drawVariantModes();
    b.hidden = mode === 'off';
    if (mode === 'off') dropVariant(b);
    else if (mode === 'shown' && !b.run && current && !current.video) askVariant(b);
  }
  function drawVariantModes() {
    variantButtons().forEach(function (b) {
      press(dlg.querySelector('.viewer-variant-modes[data-variant="' + b.dataset.variant + '"]'), 'mode', variantMode(b));
    });
  }

  function show(i, dir) {
    if (i < 0 || i >= ids.length) return;
    clearTimeout(autoTimer);
    clearTimeout(skipTimer);
    var epoch = ++displayEpoch;
    preloadEpoch++;
    if (prepared && prepared.index === i) {
      var ready = prepared;
      prepared = null;
      activate(ready);
      return;
    }
    prepared = null;
    setMessage('Loading ' + (i + 1) + ' / ' + ids.length + '...');
    var slot = 1 - visibleSlot;
    var item = itemAt(i);
    prepareMedia(slots[slot], item).then(function (media) {
      if (epoch === displayEpoch) activate({ index: i, item: item, slot: slot, media: media });
    }, function (err) {
      if (epoch === displayEpoch) skip(i, err.message, epoch, dir || 1);
    });
  }
  function activate(slide) {
    leaveVariants();
    var old = currentVideo();
    if (old) old.pause();
    slots[visibleSlot].classList.remove('active');
    slots[slide.slot].classList.add('active');
    visibleSlot = slide.slot;
    current = slide.item;
    index = slide.index;
    remainingMs = durationMs;
    startedAt = playing && !current.video ? Date.now() : null;
    setMessage('');
    if (current.video) {
      var v = slide.media;
      v.loop = looping;
      v.muted = muted;
      v.volume = volume / 5;
      v.currentTime = 0;
      v.onended = function () { if (index === slide.index) advance(); };
      v.ontimeupdate = function () { if (index === slide.index) drawTrack(); };
      v.onplay = v.onpause = updateControls;
      drawProgress();
      if (playing) playOrWait(v);
    } else {
      schedule();
    }
    updateControls();
    // After the controls: the bar's height sets the stage's, which the readout is measured on.
    zoom.attach(slide.media);
    enterVariants(slide.media);
    openLink.href = '/images/' + current.id + '/file';
    dlg.querySelectorAll('.plugin-inline').forEach(function (g) { g.dataset.scope = 'ids=' + current.id; });
    if (afterShow) {
      var merge = afterShow;
      afterShow = null;
      merge();
      return;
    }
    prefetch(index + 1);
  }
  function prefetch(i) {
    if (i >= ids.length) return;
    var epoch = ++preloadEpoch;
    var slot = 1 - visibleSlot;
    var item = itemAt(i);
    prepareMedia(slots[slot], item).then(function (media) {
      if (epoch === preloadEpoch) prepared = { index: i, item: item, slot: slot, media: media };
    }, function () {});
  }
  function skip(i, text, epoch, dir) {
    setMessage(text + ' Skipping...');
    skipTimer = setTimeout(function () {
      if (epoch !== displayEpoch) return;
      if (afterShow) { var merge = afterShow; afterShow = null; merge(); i = index; }
      if (i + dir >= 0 && i + dir < ids.length) { show(i + dir, dir); return; }
      if (!current && dir > 0 && i > 0) { show(i - 1, -1); return; }
      pause();
      setMessage(text);
      stalled = true;
    }, 700);
  }

  function schedule() {
    clearTimeout(autoTimer);
    drawProgress();
    if (!dlg.open || !current || current.video || !playing || startedAt === null) return;
    autoTimer = setTimeout(advance, remainingMs - (Date.now() - startedAt));
  }
  function drawProgress() {
    clearInterval(progressTimer);
    var done = 0;
    if (current && playing) {
      var v = currentVideo();
      if (v) done = v.duration ? v.currentTime / v.duration : 0;
      else done = 1 - (startedAt === null ? remainingMs : remainingMs - (Date.now() - startedAt)) / durationMs;
      if (v || startedAt !== null) progressTimer = setInterval(drawProgress, 100);
    }
    progress.style.width = Math.max(0, Math.min(100, Math.floor(done * 20) * 5)) + '%';
    drawTrack();
  }
  function clock(seconds) {
    var s = Math.max(0, Math.floor(seconds)), h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60);
    s %= 60;
    return (h ? h + ':' + (m < 10 ? '0' : '') : '') + m + ':' + (s < 10 ? '0' : '') + s;
  }
  function drawTrack() {
    var v = currentVideo(), at = 0, length = 0, done = 0;
    if (v) {
      length = isFinite(v.duration) ? v.duration : 0;
      at = v.currentTime;
      done = length ? at / length : 0;
    }
    var pct = Math.max(0, Math.min(100, done * 100)) + '%';
    track.querySelector('.viewer-track-fill').style.width = pct;
    track.querySelector('.viewer-track-knob').style.left = pct;
    track.setAttribute('aria-valuemax', String(Math.floor(length)));
    track.setAttribute('aria-valuenow', String(Math.floor(at)));
    document.getElementById('viewer-time-at').textContent = clock(at);
    document.getElementById('viewer-time-len').textContent = clock(length);
  }
  function seekTo(x) {
    var v = currentVideo();
    if (!v || !isFinite(v.duration)) return;
    var r = track.getBoundingClientRect();
    v.currentTime = Math.max(0, Math.min(1, (x - r.left) / r.width)) * v.duration;
    drawTrack();
  }
  function seekBy(seconds) {
    var v = currentVideo();
    if (!v || !isFinite(v.duration)) return;
    v.currentTime = Math.max(0, Math.min(v.duration, v.currentTime + seconds));
    drawTrack();
  }
  // The timer waits while an image is zoomed.
  function zoomChanged() {
    if (!current || current.video || !playing) return;
    if (zoom.atFit()) {
      if (startedAt !== null) return;
      startedAt = Date.now();
      schedule();
    } else if (startedAt !== null) {
      remainingMs = Math.max(0, remainingMs - (Date.now() - startedAt));
      startedAt = null;
      clearTimeout(autoTimer);
      drawProgress();
    }
  }
  function advance() {
    if (!dlg.open || !playing) return;
    if (index + 1 >= ids.length) { pause(); return; }
    show(index + 1);
  }
  function pause() {
    if (!playing) return;
    startedAt = null;
    playing = false;
    clearTimeout(autoTimer);
    drawProgress();
    updateControls();
  }
  function resume() {
    playing = true;
    var v = currentVideo();
    if (v) playOrWait(v);
    restartTimer();
    updateControls();
  }
  function restartTimer() {
    remainingMs = durationMs;
    startedAt = playing && current && !current.video && zoom.atFit() ? Date.now() : null;
    schedule();
  }
  // An AbortError is a play() that lost to a pause, a load or the end of a
  // short clip; only the browser refusing to play waits for Space.
  function playOrWait(v) {
    var at = index;
    setMessage('');
    v.play().catch(function (err) {
      if (err.name !== 'NotAllowedError' || index !== at) return;
      setMessage('Press Space to play the video.');
    });
  }
  function go(delta) {
    var target = Math.max(0, Math.min(ids.length - 1, index + delta));
    if (index >= 0 && target !== index) show(target, delta === -1 || delta >= ids.length ? -1 : 1);
  }
  function restart() {
    var v = currentVideo();
    if (!v) return;
    v.currentTime = 0;
    if (playing) v.play().catch(function () {});
  }
  function toggleLoop() {
    looping = !looping;
    var v = currentVideo();
    if (v) v.loop = looping;
    updateControls();
  }
  function toggleMuted() {
    muted = !muted;
    var v = currentVideo();
    if (v) v.muted = muted;
    updateControls();
  }
  function toggleFullscreen() {
    if (document.fullscreenElement) {
      leavingFullscreen = true;
      document.exitFullscreen().catch(function () {});
    } else {
      enterFullscreen();
    }
  }
  // A close can land while the request is pending, and teardown then has no
  // fullscreen to leave.
  function enterFullscreen() {
    document.documentElement.requestFullscreen().then(function () {
      if (!dlg.open) { document.exitFullscreen().catch(function () {}); return; }
      // The fullscreen root joins the top layer above the open dialog and
      // paints the page over the show; reopening puts the show back on top.
      restacks++;
      dlg.close();
      dlg.showModal();
    }, function () {});
  }

  function updateControls() {
    var v = currentVideo(), running = !!v && !v.paused;
    position.textContent = (index + 1) + ' / ' + ids.length;
    var show = button('show');
    show.disabled = ids.length < 2;
    show.setAttribute('aria-pressed', String(playing));
    show.setAttribute('aria-label', playing ? 'Stop the slideshow' : 'Start the slideshow');
    var play = button('play');
    play.classList.toggle('playing', running);
    play.setAttribute('aria-label', running ? 'Pause video' : 'Play video');
    track.parentNode.classList.toggle('still', !v);
    track.parentNode.classList.toggle('silent', !!v && current.silent);
    dlg.querySelectorAll('[data-viewer="first"], [data-viewer="previous"]').forEach(function (b) { b.disabled = index <= 0; });
    dlg.querySelectorAll('[data-viewer="next"], [data-viewer="last"]').forEach(function (b) { b.disabled = index >= ids.length - 1; });
    press(document.getElementById('viewer-loop'), 'loop', looping ? 1 : 0);
    button('mute').setAttribute('aria-pressed', String(!muted));
    press(document.getElementById('viewer-fullscreen'), 'fullscreen', document.fullscreenElement ? 1 : 0);
  }

  function destination() {
    var id = index >= 0 ? ids[index] : 0;
    if (!id) return '';
    if (detailStart) return id === detailStart ? '' : '/images/' + id + detailBack;
    if (document.querySelector('.thumb-card[data-id="' + id + '"]')) return '';
    var params = new URLSearchParams(window.location.search);
    params.delete('page');
    params.set('at', id);
    return '/?' + params + '#img-' + id;
  }
  function leave() {
    var url = destination();
    if (!url) { dlg.close(); return; }
    pause();
    window.location.href = url;
  }
  function drop() {
    if (!dlg || !dlg.open) return;
    index = -1;
    teardown();
    dlg.close();
  }
  function teardown() {
    displayEpoch++;
    preloadEpoch++;
    clearTimeout(autoTimer);
    clearTimeout(skipTimer);
    clearInterval(progressTimer);
    closeMenu();
    leaveVariants();
    prepared = null;
    current = null;
    afterShow = null;
    runEpoch++;
    zoom.attach(null);
    slots.forEach(clearSlot);
    if (document.fullscreenElement) document.exitFullscreen().catch(function () {});
  }
  function ensure() {
    if (dlg && dlg.isConnected) return true;
    dlg = document.getElementById('viewer-dialog');
    if (!dlg) return false;
    slots = Array.from(dlg.querySelectorAll('.viewer-slot'));
    message = document.getElementById('viewer-message');
    position = document.getElementById('viewer-position');
    menu = document.getElementById('viewer-menu');
    progress = dlg.querySelector('.viewer-progress span');
    track = document.getElementById('viewer-track');
    document.getElementById('viewer-volume').addEventListener('click', function (e) {
      var r = this.getBoundingClientRect();
      setVolume(Math.ceil((e.clientX - r.left) / r.width * 5));
      if (muted) toggleMuted();
    });
    track.addEventListener('pointerdown', function (e) {
      if (e.button !== 0 || !currentVideo()) return;
      track.setPointerCapture(e.pointerId);
      seekTo(e.clientX);
    });
    track.addEventListener('pointermove', function (e) {
      if (track.hasPointerCapture(e.pointerId)) seekTo(e.clientX);
    });
    dlg.addEventListener('click', function (e) {
      var b = e.target.closest('[data-viewer]');
      if (b) { actions[b.dataset.viewer](); return; }
      b = e.target.closest('.viewer-variant');
      if (b) { clickVariant(b); return; }
      b = e.target.closest('#viewer-menu button');
      if (!b) return;
      if (b.dataset.duration) {
        try { localStorage.setItem('monbooru_slideshow_duration', b.dataset.duration); } catch (err) {}
        setDuration(parseInt(b.dataset.duration, 10));
        restartTimer();
      } else if (b.dataset.loop) {
        if ((b.dataset.loop === '1') !== looping) toggleLoop();
      } else if (b.dataset.opacity) {
        try { localStorage.setItem('monbooru_viewer_opacity', b.dataset.opacity); } catch (err) {}
        setOpacity(b.dataset.opacity);
      } else if (b.dataset.fullscreen) {
        if ((b.dataset.fullscreen === '1') !== !!document.fullscreenElement) toggleFullscreen();
      } else if (b.dataset.mode) {
        setVariantMode(dlg.querySelector('.viewer-variant[data-variant="' + b.parentNode.dataset.variant + '"]'), b.dataset.mode);
      } else if (b.dataset.zoom) {
        if (b.dataset.zoom === 'fit') zoom.fit(); else zoom.oneToOne();
      }
    });
    dlg.addEventListener('pointerdown', function (e) {
      menuPress = false;
      if (menu.hidden || menu.contains(e.target) || button('menu').contains(e.target)) return;
      closeMenu();
      if (e.target.closest('.viewer-bar')) return;
      e.stopPropagation();
      menuPress = true;
    }, true);
    dlg.addEventListener('click', function (e) {
      if (!menuPress) return;
      menuPress = false;
      e.preventDefault();
      e.stopPropagation();
    }, true);
    ['pointerdown', 'wheel', 'dblclick'].forEach(function (type) {
      menu.addEventListener(type, function (e) { e.stopPropagation(); });
    });
    openLink = document.getElementById('viewer-open');
    var stage = dlg.querySelector('.viewer-stage');
    zoom = zoomer(stage, {
      label: document.getElementById('viewer-zoom'),
      onChange: zoomChanged,
      onOutside: function (e) {
        // A disabled side strip lets its press through to the stage.
        var side = Array.from(stage.querySelectorAll('.reader-side')).some(function (s) {
          var r = s.getBoundingClientRect();
          return e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom;
        });
        if (side) return;
        leave();
        var swallow = function (c) { if (c.isTrusted) { c.preventDefault(); c.stopPropagation(); } };
        window.addEventListener('click', swallow, true);
        setTimeout(function () { window.removeEventListener('click', swallow, true); }, 500);
      },
    });
    onSwipe(stage, function () { if (zoom.atFit()) actions.previous(); }, function () { if (zoom.atFit()) actions.next(); });
    dlg.addEventListener('close', function () {
      if (restacks) { restacks--; return; }
      var id = index >= 0 ? ids[index] : 0;
      var url = destination();
      teardown();
      if (url) { window.location.href = url; return; }
      var cards = Array.from(document.querySelectorAll('.thumb-card'));
      var card = id && document.querySelector('.thumb-card[data-id="' + id + '"]');
      if (card) setFocused(cards, cards.indexOf(card));
    });
    if (!documentBound) bindDocument();
    return true;
  }
  function bindDocument() {
    documentBound = true;
    document.body.addEventListener('htmx:beforeHistorySave', drop);
    window.addEventListener('pagehide', drop);
    document.body.addEventListener('action-flash', function (e) {
      var text = new DOMParser().parseFromString(e.detail.text, 'text/html').body.textContent;
      if (dlg && dlg.open && text) say(text);
    });
    // On the document: a button disabled under focus drops it out of the dialog.
    document.addEventListener('keydown', function (e) {
      if (!dlg || !dlg.open || chorded(e) || e.defaultPrevented) return;
      if (e.key === 'x' && chordDigitTargets(chordMap.x).length) {
        e.preventDefault();
        enterChord(chordMap.x, 'x');
        // The page under the dialog cannot show it.
        dlg.appendChild(document.querySelector('.chord-leader-hint'));
        markChordDigits();
        return;
      }
      if (e.key === 'Escape') {
        e.preventDefault();
        if (menu.hidden) leave(); else closeMenu();
        return;
      }
      if (zoom.handleKey(e)) return;
      if (e.shiftKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
        e.preventDefault();
        seekBy(e.key === 'ArrowLeft' ? -10 : 10);
        return;
      }
      if (e.key === 'u') {
        var copy = document.querySelector('#viewer-dialog .viewer-variant:not([hidden])');
        if (copy) { e.preventDefault(); copy.click(); }
        return;
      }
      var action = keys[e.key];
      if (!action) return;
      e.preventDefault();
      actions[action]();
    });
    // In fullscreen the browser keeps Esc to itself, so a fullscreen exit
    // the viewer did not ask for is that Esc.
    document.addEventListener('fullscreenchange', function () {
      if (dlg) press(document.getElementById('viewer-fullscreen'), 'fullscreen', document.fullscreenElement ? 1 : 0);
      if (document.fullscreenElement || !dlg) return;
      if (dlg.open && !leavingFullscreen) leave();
      leavingFullscreen = false;
    });
  }

  function setList(data) {
    ids = data.ids;
    videos = new Set(data.videos);
    silent = new Set(data.silent);
  }
  function open(data) {
    setList(data);
    stalled = false;
    index = -1;
    current = null;
    prepared = null;
    visibleSlot = 0;
    playing = false;
    muted = true;
    looping = false;
    setDuration(readPref('monbooru_slideshow_duration', 5, durations));
    setOpacity(readPref('monbooru_viewer_opacity', 95, opacities));
    setVolume(readPref('monbooru_viewer_volume', 5, [1, 2, 3, 4, 5]));
    drawVariantModes();
    document.querySelectorAll('#viewer-fullscreen button').forEach(function (b) { b.disabled = !document.fullscreenEnabled; });
    updateControls();
    document.querySelectorAll('.detail-video').forEach(function (v) { v.pause(); });
    dlg.classList.toggle('bar-hidden', barHidden());
    dlg.showModal();
    show(data.start);
  }

  return {
    // Modifier and middle clicks keep the link's own navigation.
    click: function (e) {
      if (e.button === 1 || e.ctrlKey || e.metaKey || e.shiftKey) return true;
      var btn = document.getElementById('viewer-btn');
      if (!btn) return true;
      e.preventDefault();
      viewer.start(btn);
      return false;
    },
    start: function (btn) {
      if (!ensure() || dlg.open) return;
      var flash = document.querySelector('[data-action-flash]');
      var startID = Number(btn.dataset.start) || 0;
      var firstID = startID;
      var run = ++runEpoch;
      var params;
      detailStart = startID;
      detailBack = btn.dataset.back || '';
      // The page already holds this image, so it shows before the search answers.
      var shown = startID && btn.dataset.playable === '1';
      if (shown) open({ ids: [startID], videos: btn.dataset.video === '1' ? [startID] : [], silent: btn.dataset.silent === '1' ? [startID] : [], start: 0 });
      if (startID) {
        if (!btn.dataset.walk) return;
        params = new URLSearchParams({ scope: 'search', q: btn.dataset.q, sort: btn.dataset.sort, order: btn.dataset.order, seed: btn.dataset.seed, next: btn.dataset.next });
      } else {
        var focused = document.querySelector('.thumb-card.focused');
        if (focused) firstID = Number(focused.dataset.id);
        var scope = selectAllMatching || pickedIDs.length === 0 ? 'search' : 'selection';
        var parts = batchScopeParams(scope, flash);
        if (!parts) return;
        params = new URLSearchParams(['scope=' + scope].concat(parts).join('&'));
      }
      params.set('start', firstID);
      postForm('/internal/slideshow', params, {
        flashId: flash.id,
        onOK: function (res) {
          res.json().then(function (data) {
            if (!shown) {
              if (!data.ids.length) { setFlashText(flash, 'warn', 'No images to play.'); return; }
              open(data);
              return;
            }
            if (run !== runEpoch) return;
            var merge = function () {
              var at = data.ids.indexOf(startID);
              if (at < 0) {
                at = Math.min(data.start, data.ids.length);
                data.ids.splice(at, 0, startID);
              }
              if (videos.has(startID)) data.videos.push(startID);
              if (silent.has(startID)) data.silent.push(startID);
              setList(data);
              index = at;
              updateControls();
              prefetch(index + 1);
            };
            // The image still loading owns the spare slot until it shows.
            if (current) merge();
            else if (stalled) { stalled = false; merge(); if (index + 1 < ids.length) show(index + 1, 1); else if (index > 0) show(index - 1, -1); }
            else afterShow = merge;
          });
        }
      });
    },
  };
})();

function openReaderJumpDialog() {
  var dlg = document.getElementById('reader-jump-dialog');
  if (!dlg) return false;
  dlg.showModal();
  var inp = document.getElementById('reader-jump-input');
  if (inp) { inp.focus(); inp.select(); }
  return true;
}

function handleReaderKey(e) {
  var reader = document.getElementById('reader');
  if (!reader || chorded(e)) return false;
  if (e.target.tagName.toLowerCase() === 'input') return false;
  if (document.querySelector('dialog[open]')) return false;
  var page = parseInt(reader.dataset.page, 10) || 1;
  var total = parseInt(reader.dataset.total, 10) || 1;
  var detail = reader.dataset.detailUrl;
  function go(p) {
    if (p < 1) p = 1; if (p > total) p = total;
    if (p === page) return;
    // Keep the current query: without from=pages the next Esc lands on
    // the detail page, not the pages grid.
    var url = new URL(window.location.href);
    url.searchParams.set('page', String(p));
    url.hash = '';
    window.location.href = url.pathname + url.search;
  }
  if (readerZoom && readerZoom.handleKey(e)) return true;
  switch (e.key) {
    case 'ArrowRight': case 'l': case ' ':
      e.preventDefault(); go(page + 1); return true;
    case 'ArrowLeft': case 'h':
      e.preventDefault(); go(page - 1); return true;
    case 'Home':
      e.preventDefault(); go(1); return true;
    case 'End':
      e.preventDefault(); go(total); return true;
    case 'p':
      if (openReaderJumpDialog()) e.preventDefault();
      return true;
    case 'P':
      var pagesLink = document.querySelector('.reader-pages');
      if (pagesLink && pagesLink.href) {
        e.preventDefault();
        window.location.href = pagesLink.href;
        return true;
      }
      return false;
    case 'o':
      e.preventDefault();
      var openLink = document.querySelector('.reader-open');
      if (openLink) openLink.click();
      return true;
    case 'e':
      var extractForm = document.querySelector('.reader-extract');
      if (extractForm) {
        e.preventDefault();
        extractForm.requestSubmit();
        return true;
      }
      return false;
    case 'b':
      e.preventDefault();
      toggleBar(reader);
      return true;
    case 'Escape': case 'Backspace':
      e.preventDefault();
      window.location.href = detail;
      return true;
  }
  return false;
}

// The modal also keeps a second click off the button while the diff loads.
function ptrContribOpen() {
  var load = document.getElementById('ptr-contrib-loading');
  if (load && !load.open) load.showModal();
}

// A loading modal already closed means Escape cancelled the wait, so the
// answer is dropped.
function ptrContribOpened() {
  var load = document.getElementById('ptr-contrib-loading');
  if (load && !load.open) return;
  if (load) load.close();
  var dlg = document.getElementById('ptr-contrib-dialog');
  if (dlg) dlg.showModal();
  else htmx.trigger(document.body, 'ptr-contrib-closed');
}

function ptrContribRefresh(form) {
  var counts = [];
  form.querySelectorAll('.ptr-hunk-wrap').forEach(function(w) {
    var boxes = w.querySelectorAll('.ptr-row input[type="checkbox"]');
    var n = w.querySelectorAll('.ptr-row input[type="checkbox"]:checked').length;
    counts.push(n);
    var live = w.querySelector('.ptr-live');
    if (live) live.textContent = n + '/' + boxes.length;
    var box = w.querySelector('[data-reason]');
    if (box) {
      var was = box.hidden;
      box.hidden = n === 0;
      var input = box.querySelector('input');
      if (input) input.required = n > 0;
      if (n > 0 && was && input) input.focus();
    }
  });
  var pull = form.dataset.verb === 'pull';
  var adds = pull ? counts.reduce(function(a, b) { return a + b; }, 0) : counts[0] || 0;
  var pets = pull ? 0 : counts[1] || 0;
  var noun = form.dataset.noun, parts = [];
  if (adds) parts.push(form.dataset.verb + ' ' + adds + ' ' + noun + (adds > 1 ? 's' : ''));
  if (pets) parts.push('petition the removal of ' + pets + ' ' + noun + (pets > 1 ? 's' : ''));
  var summary = form.querySelector('#ptr-contrib-summary');
  if (summary) summary.textContent = parts.length ? 'asks to ' + parts.join(' and ') + '.' : 'nothing selected yet.';
  var send = form.querySelector('#ptr-contrib-send, #ptr-lookup-pull');
  if (!send) return;
  var none = form.dataset.none || '';
  send.disabled = (adds + pets) === 0 && !none;
  if (pull && send.id === 'ptr-contrib-send') send.textContent = parts[0] || none || 'pull ' + noun + 's';
}

document.body.addEventListener('change', function(e) {
  var form = e.target.closest && e.target.closest('#ptr-contrib-form');
  if (form) ptrContribRefresh(form);
});

document.addEventListener('click', function(e) {
  var form = e.target.closest('#ptr-contrib-form');
  if (!form) return;
  var bulk = e.target.closest('[data-bulk]');
  if (bulk) {
    bulk.closest('.ptr-hunk-wrap').querySelectorAll('label.ptr-row input[type="checkbox"]').forEach(function(c) {
      c.checked = bulk.dataset.bulk === 'all';
    });
    ptrContribRefresh(form);
    return;
  }
  // Keyed on the label: the click it forwards to its checkbox carries no
  // modifier flags.
  var row = e.target.closest('label.ptr-row');
  if (!row) return;
  var wrap = row.closest('.ptr-hunk-wrap');
  var rows = Array.prototype.slice.call(wrap.querySelectorAll('label.ptr-row'));
  var i = rows.indexOf(row);
  var last = wrap.ptrContribAnchor;
  if (e.shiftKey && last !== undefined && last !== i) {
    e.preventDefault();
    var state = rows[last].querySelector('input[type="checkbox"]').checked;
    var from = Math.min(last, i), to = Math.max(last, i);
    for (var k = from; k <= to; k++) {
      rows[k].querySelector('input[type="checkbox"]').checked = state;
    }
    ptrContribRefresh(form);
  }
  wrap.ptrContribAnchor = i;
});

// Captured: a dialog's close event does not bubble.
document.addEventListener('close', function(e) {
  if (e.target.id === 'ptr-contrib-dialog') htmx.trigger(document.body, 'ptr-contrib-closed');
}, true);

document.addEventListener('mouseover', function(e) {
  const card = e.target.closest('.thumb-card');
  if (!card) return;
  const img = card.querySelector('.thumb-img');
  const hoverSrc = card.dataset.hover;
  if (!img || !hoverSrc || img.dataset.hovering) return;
  img.dataset.orig = img.src;
  img.dataset.hovering = '1';
  img.onerror = function() {
    img.src = img.dataset.orig || '';
    delete img.dataset.orig;
    delete img.dataset.hovering;
    img.onerror = null;
  };
  img.src = hoverSrc;
});

document.addEventListener('mouseout', function(e) {
  const card = e.target.closest('.thumb-card');
  if (!card || (e.relatedTarget && card.contains(e.relatedTarget))) return;
  const img = card.querySelector('.thumb-img');
  if (!img || !img.dataset.orig) return;
  img.src = img.dataset.orig;
  delete img.dataset.orig;
  delete img.dataset.hovering;
  img.onerror = null;
});

function toggleAnnotations(btn) {
  var media = btn.closest('.detail-media');
  if (!media) return;
  var hidden = media.classList.toggle('annotations-hidden');
  btn.textContent = hidden ? '[show annotations]' : '[hide annotations]';
}

// The form's _gallery field is for a page without JS; postForm sends the header.
function extractReaderPage(form) {
  postForm(form.action, null, {
    hx: true,
    onOK: function(res) { window.location.href = res.headers.get('HX-Redirect'); },
    onErr: function() { showPageNotice('Could not extract this page.'); }
  });
}

document.addEventListener('click', function (e) {
  var btn = e.target.closest('.btn-tagger-cmd');
  if (!btn) return;
  var dlg = document.getElementById('tagger-cmd-dialog');
  if (!dlg) return;
  var host = btn.dataset.hostCmd || '';
  document.getElementById('tagger-cmd-name').textContent = btn.dataset.taggerName || '';
  document.getElementById('tagger-cmd-desc').textContent = btn.dataset.taggerDesc || '';
  document.getElementById('tagger-cmd-gated').hidden = !btn.dataset.gated;
  document.getElementById('tagger-cmd-host').textContent = host;
  document.getElementById('tagger-cmd-host-copy').dataset.copy = host;
  var lacking = (btn.dataset.lacking || '').split(' ').filter(Boolean);
  dlg.querySelectorAll('.tagger-cmd-lacks tr').forEach(function (tr) {
    tr.hidden = lacking.length > 0 && lacking.indexOf(tr.dataset.worker) < 0;
  });
  dlg.showModal();
});

function autotagWorkerBoxes(form) {
  return Array.from(form.querySelectorAll('.autotag-workers input[name="workers"]'));
}

// The ticks last chosen, by worker name; a worker never ticked or left
// out gets the default.
function autotagWorkerTicks() {
  try { return JSON.parse(localStorage.getItem('monbooru_autotag_workers')) || {}; } catch (e) { return {}; }
}

function resetAutotagWorkers(form) {
  var kept = autotagWorkerTicks();
  autotagWorkerBoxes(form).forEach(function(box) {
    var known = Object.prototype.hasOwnProperty.call(kept, box.value);
    box.checked = known ? kept[box.value] === true : !box.hasAttribute('data-local') && !box.hasAttribute('data-on-demand');
    box.dataset.auto = !known && box.hasAttribute('data-on-demand') ? '1' : '';
  });
  updateAutotagWorkers(form);
}

function keepAutotagWorkers(form, flash) {
  var boxes = autotagWorkerBoxes(form);
  if (!boxes.length) return true;
  if (!boxes.some(function(b) { return b.checked && !b.disabled; })) {
    setFlashText(flash, 'err', 'Tick a worker.');
    return false;
  }
  var kept = autotagWorkerTicks();
  boxes.forEach(function(b) {
    if (!b.disabled && b.dataset.auto !== '1') kept[b.value] = b.checked;
  });
  try { localStorage.setItem('monbooru_autotag_workers', JSON.stringify(kept)); } catch (e) {}
  return true;
}

// The local worker, left out at first, is ticked while a tagger the job
// runs is held by no other ticked worker, since the pool would send those
// calls there; unticked once one is, unless it was clicked.
function updateAutotagWorkers(form) {
  var tagger = (form.querySelector('input[name="tagger_name"]:checked') || {}).value || '';
  var needed = tagger ? [tagger] : Array.prototype.map.call(
    form.querySelectorAll('input[name="tagger_name"]:not([value=""])'), function(r) { return r.value; });
  autotagWorkerBoxes(form).forEach(function(box) {
    var holds = (box.getAttribute('data-holds') || '').split(' ');
    var ok = needed.some(function(n) { return holds.indexOf(n) >= 0; });
    var lacks = box.parentNode.querySelector('[data-lacks]');
    if (!ok && !box.disabled) {
      box.dataset.was = box.checked ? '1' : '';
      box.checked = false;
    } else if (ok && box.disabled) {
      box.checked = box.dataset.was === '1';
    }
    box.disabled = !ok;
    lacks.hidden = ok;
    lacks.textContent = ok ? '' : '(no ' + (tagger || 'enabled tagger') + ')';
  });
  var can = autotagWorkerBoxes(form).filter(function(b) { return !b.disabled; });
  can.forEach(function(b) {
    if (b.hasAttribute('data-on-demand') && b.dataset.auto === '1') b.checked = can.length === 1;
  });
  var local = form.querySelector('.autotag-workers input[data-local]');
  var auto = local && local.dataset.auto === '1';
  var ticked = autotagWorkerBoxes(form).filter(
    function(b) { return b.checked && !b.disabled && !(auto && b === local); });
  var covered = needed.every(function(n) {
    return ticked.some(function(b) { return (b.getAttribute('data-holds') || '').split(' ').indexOf(n) >= 0; });
  });
  if (!local || local.disabled) { hintAutotagWorkers(form); return; }
  if (!covered && !local.checked) {
    local.checked = true;
    local.dataset.auto = '1';
  } else if (covered && auto) {
    local.checked = false;
    local.dataset.auto = '';
  }
  hintAutotagWorkers(form);
}

function hintAutotagWorkers(form) {
  var tagger = (form.querySelector('input[name="tagger_name"]:checked') || {}).value || '';
  var needed = tagger ? [tagger] : Array.prototype.map.call(
    form.querySelectorAll('input[name="tagger_name"]:not([value=""])'), function(r) { return r.value; });
  autotagWorkerBoxes(form).forEach(function(b) {
    if (!b.disabled) b.parentNode.querySelector('[data-lacks]').hidden = true;
  });
  var calls = {};
  needed.forEach(function(n) {
    var r = form.querySelector('input[name="tagger_name"][value="' + n + '"]');
    var k = (r && r.getAttribute('data-call')) || n;
    (calls[k] = calls[k] || []).push(n);
  });
  var boxes = autotagWorkerBoxes(form).filter(
    function(b) { return b.checked && !b.disabled; });
  var holdsOf = function(b) { return (b.getAttribute('data-holds') || '').split(' '); };
  var whole = function(b, g) { var h = holdsOf(b); return g.every(function(n) { return h.indexOf(n) >= 0; }); };
  boxes.forEach(function(box) {
    var h = holdsOf(box), taker = null;
    var works = Object.keys(calls).some(function(k) {
      var g = calls[k];
      if (!g.some(function(n) { return h.indexOf(n) >= 0; })) return false;
      if (whole(box, g)) return true;
      var other = boxes.filter(function(b) { return whole(b, g); })[0];
      if (other) taker = taker || other.value;
      return !other;
    });
    var lacks = box.parentNode.querySelector('[data-lacks]');
    lacks.hidden = works;
    lacks.textContent = works ? '' : '(' + taker + ' takes these)';
  });
}

function applyPTRSpelling(btn) {
  var input = document.getElementById('ptr-lookup-as');
  var form = document.getElementById('ptr-lookup-form');
  if (!input || !form) return;
  input.value = btn.dataset.spelling;
  form.requestSubmit();
}

document.addEventListener('DOMContentLoaded', function() {
  if (!document.getElementById('pages-grid-page')) return;
  var hash = window.location.hash;
  if (!hash || hash.indexOf('#page-') !== 0) return;
  var target = document.querySelector(hash + '.manga-page-cell');
  if (!target) return;
  var cells = Array.from(document.querySelectorAll('.manga-page-cell'));
  setFocused(cells, cells.indexOf(target), 'center');
});

keyHooks.first.push(handleReaderKey, handlePagesGridKey);
backPageIds.push('pages-grid-page');

keyHooks.keys.push(function(e) {
  if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && e.target.matches('.detail-video') && !focusedTagRow()) return true;
  if (e.key === ',') { if (cycleRatingCeiling(-1)) { e.preventDefault(); return true; } }
  if (e.key === '.') { if (cycleRatingCeiling(+1)) { e.preventDefault(); return true; } }
  if (e.key === 'R') {
    var readBtn = document.querySelector('.btn-manga-action.btn-read');
    if (readBtn) { e.preventDefault(); window.location.href = readBtn.href; return true; }
    var firstPage = document.querySelector('#pages-grid-page #page-1 a');
    if (firstPage) { e.preventDefault(); window.location.href = firstPage.href; return true; }
  }
  if (e.key === 'P' && isDetailPage()) {
    var pagesBtn = document.querySelector('.btn-manga-action.btn-pages');
    if (pagesBtn) { e.preventDefault(); window.location.href = pagesBtn.href; return true; }
  }
  if (e.key === 'C' && isDetailPage()) {
    if (clickFirstSelector(['.btn-manga-action.btn-generate-collection'])) { e.preventDefault(); return true; }
  }
  if (e.key === 't') {
    if (batchBarVisible()) {
      if (!document.querySelector('#batch-bar.visible .btn-autotag:not([disabled])')) return true;
      e.preventDefault(); openBatchAutotagDialog('selection'); return true;
    }
    if (isDetailPage()) {
      if (clickFirstSelector(['.btn-autotag:not([disabled])'])) { e.preventDefault(); return true; }
    }
  }
  if (e.key === 'S' && batchBarVisible()) { e.preventDefault(); openBatchSourceDialog('selection'); return true; }
  if (e.key === 'L') {
    if (batchBarVisible()) {
      if (document.querySelector('#batch-bar.visible .peer-accent:not([disabled])')) {
        e.preventDefault(); openBatchLookupDialog('selection'); return true;
      }
    }
    if (clickFirstSelector(['.add-tag-form .btn-hash-lookup:not([disabled])'])) { e.preventDefault(); return true; }
  }
  if (e.key === 'v') {
    if (clickFirstSelector(['#viewer-btn'])) { e.preventDefault(); return true; }
  }
  return false;
});

// Against fingerprinting, some browsers hand a page noise for what it drew,
// and the copy would be made of that.
function canvasReadsTrue() {
  var ctx = document.createElement('canvas').getContext('2d');
  ctx.fillStyle = 'rgb(40, 160, 240)';
  ctx.fillRect(0, 0, 8, 8);
  var want = [40, 160, 240, 255];
  return ctx.getImageData(0, 0, 8, 8).data.every(function(v, i) { return Math.abs(v - want[i % 4]) <= 8; });
}

// The write starts inside the click and takes the PNG as a promise: a large
// image encodes for seconds, past what a browser allows after a click.
function copyImage(btn) {
  if (!canvasReadsTrue()) {
    showActionFlash("Could not copy the image: this browser's fingerprinting protection blocks it.", 'err');
    return;
  }
  var img = document.querySelector('.detail-img');
  btn.disabled = true;
  var png = img.decode().then(function() {
    if (img.dataset.fallback) throw new Error('the page shows the thumbnail');
    var canvas = document.createElement('canvas');
    canvas.width = img.naturalWidth;
    canvas.height = img.naturalHeight;
    canvas.getContext('2d').drawImage(img, 0, 0);
    return new Promise(function(resolve, reject) {
      canvas.toBlob(function(blob) { blob ? resolve(blob) : reject(new Error('no PNG')); });
    });
  });
  navigator.clipboard.write([new ClipboardItem({'image/png': png})]).then(function() {
    showActionFlash('Image copied, ' + img.naturalWidth + ' × ' + img.naturalHeight + '.', 'ok');
  }, function() {
    showActionFlash('Could not copy the image.', 'err');
  }).then(function() { btn.disabled = false; });
}

document.addEventListener('DOMContentLoaded', function () {
  var sound = document.getElementById('video-sound');
  if (!sound) return;
  var vid = document.querySelector('.detail-video');
  var note = document.getElementById('video-sound-note');
  var key = 'monbooru_video_sound';
  var changed = false;

  function restore() {
    var enabled = false;
    try { enabled = localStorage.getItem(key) === '1'; } catch (e) {}
    if (sound.checked === enabled) return;
    sound.checked = enabled;
    vid.muted = !enabled;
    note.textContent = '';
  }

  // The player's own mute button changes only this clip.
  sound.addEventListener('change', function () {
    changed = true;
    vid.muted = !sound.checked;
    note.textContent = '';
    try { localStorage.setItem(key, sound.checked ? '1' : '0'); }
    catch (e) { note.textContent = 'Could not save this setting in this browser.'; }
  });
  restore();
  sound.closest('.detail-video-sound').hidden = false;
  window.addEventListener('pageshow', function (e) { if (e.persisted) restore(); });

  if (!sound.checked) return;
  vid.play().catch(function (err) {
    // A muted retry must not undo a later choice or restart playback behind the viewer.
    if (err.name !== 'NotAllowedError' || changed || vid.muted || !vid.paused) return;
    if (document.querySelector('#viewer-dialog[open]')) return;
    vid.muted = true;
    note.textContent = 'Your browser blocked autoplay with sound.';
    vid.play().catch(function () {});
  });
});

var pausedAtSpace = null;

function togglePlay(vid) {
  if (vid.paused) vid.play(); else vid.pause();
}

keyHooks.space.push(function(e) {
  var vid = document.querySelector('.detail-video');
  if (!vid) return false;
  e.preventDefault();
  if (e.target !== vid) togglePlay(vid);
  else if (!e.repeat) pausedAtSpace = vid.paused;
  return true;
});

document.addEventListener('keyup', function(e) {
  if (e.key !== ' ' || pausedAtSpace === null) return;
  var untouched = e.target.paused === pausedAtSpace;
  pausedAtSpace = null;
  if (untouched) togglePlay(e.target);
});

chordMap.t.p = ['#tag-batch-bar:not([hidden]) #btn-batch-ptr:not([disabled])'];
chordMap.e.s = ['.btn-add-source'];
chordMap.e.a = ['.btn-add-annotation'];

digitHooks.push(function(node) {
  var viewing = document.querySelector('#viewer-dialog[open]');
  if (viewing && node === chordMap.x) return document.querySelectorAll('#viewer-dialog .plugin-btn:not(:disabled)');
  return null;
});

surfaceHooks.push(function() { return document.getElementById('pages-grid-page') && 'pages'; });
surfaceHooks.push(function() { return document.getElementById('viewer-btn') && 'viewer'; });

refreshHolds.push(function() { return document.querySelector('#viewer-dialog[open]'); });

jobReloads['relations-page'].push('phash');

Object.assign(suggestPairs, {
  'source-suggest': {input: 'source-site-input'},
  'batch-source-suggest': {input: 'batch-source-site'},
  'generate-collection-suggest': {input: 'generate-collection-input'},
  'ptr-lookup-suggest': {input: 'ptr-lookup-as', clearOnEmpty: true},
});

document.addEventListener('DOMContentLoaded', function () {
  var stage = document.querySelector('.reader-stage');
  if (stage) {
    readerZoom = zoomer(stage, { label: document.getElementById('reader-zoom') });
    readerZoom.attach(stage.querySelector('.reader-img'));
    var follow = function (sel) {
      return function () { var a = stage.querySelector(sel); if (a && readerZoom.atFit()) window.location.href = a.href; };
    };
    onSwipe(stage, follow('a.reader-side-prev'), follow('a.reader-side-next'));
  }
});
