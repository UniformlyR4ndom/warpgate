import { html, text, sel } from './html.js';
import { useRef, useEffect, useLayoutEffect, useState } from '../vendor/hooks.module.js';
import { state, settings, clipSearchScopes } from '../store.js';
import { formatTS, saveURL } from '../lib/util.js';
import { visibleClipItems, submitClip, canSubmitClip, resetClipDraft, editClip, deleteClip, copyClip, downloadClip,
         handleClipPaste, removePendingAttachment, ensureAttachment, retryAttachment, openAttachment, isBlobURL,
         isAttachmentRemoved, toggleRemoveAttachment, downloadAttachment } from '../lib/clipboard.js';

const DOWNLOAD_ICON = html`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><polyline points="7 10 12 15 17 10"></polyline><line x1="12" y1="15" x2="12" y2="3"></line></svg>`;

const COPY_ICON = html`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>`;

const EDIT_ICON = html`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.828 2.828 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"></path></svg>`;

const ROBOT_ICON = html`<svg class="clip-source-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="6" width="16" height="14" rx="2"></rect><path d="M8 6V3M16 6V3"></path><rect x="7.5" y="10" width="3" height="3" fill="currentColor" stroke="none"></rect><rect x="13.5" y="10" width="3" height="3" fill="currentColor" stroke="none"></rect><path d="M9 16.5h6"></path></svg>`;

function captionKey(e) {
  if (e.key === 'Enter') e.preventDefault();
}

function Segments(props) {
  return props.segs.map((seg, i) => html`<span key=${i} class=${seg.m ? 'clip-hl' : ''}>${seg.t}</span>`);
}

function Composer(props) {
  var editing = state.clipEditId !== null;
  function onTitleKey(e) {
    if (e.key === 'Escape') { e.preventDefault(); resetClipDraft(); }
    if (e.key === 'Enter')  { e.preventDefault(); props.textareaRef.current.focus(); }
  }
  function onTextKey(e) {
    if (e.key === 'Escape') { e.preventDefault(); resetClipDraft(); }
  }
  return html`
    <div class="clip-compose">
      <input type="text" class="clip-title-input" ...${text(state, 'clipTitle')} maxlength="200" placeholder="Title (optional)"
             onPaste=${handleClipPaste} onKeyDown=${onTitleKey} disabled=${state.clipSubmitting} />
      <textarea class="clip-textarea" ...${text(state, 'clipText')} ref=${props.textareaRef}
                placeholder="Type a note, or paste an image…" onPaste=${handleClipPaste} onKeyDown=${onTextKey}
                disabled=${state.clipSubmitting}></textarea>
      ${state.pendingAttachments.length > 0 && html`
        <div class="clip-pending">
          ${state.pendingAttachments.map((pa, i) => html`
            <div class="clip-fig" key=${pa.url}>
              <div class="clip-thumb">
                <img src=${pa.url} alt="" />
                <button class="clip-thumb-del" onClick=${() => removePendingAttachment(i)} title="Remove image"
                        disabled=${state.clipSubmitting}>✕</button>
              </div>
              <input type="text" class="clip-caption-input" ...${text(state.pendingAttachments[i], 'caption')} maxlength="200"
                     placeholder="Caption" title=${pa.caption || 'Caption (optional); also used as the download file name'}
                     onKeyDown=${captionKey} disabled=${state.clipSubmitting} />
            </div>`)}
        </div>`}
      <div class="clip-btn-row">
        <button class="choose-btn" onClick=${submitClip} disabled=${!canSubmitClip() || state.clipSubmitting}>${editing ? 'Update' : 'Submit'}</button>
        ${editing && html`<button class="choose-btn" onClick=${resetClipDraft} disabled=${state.clipSubmitting}>Cancel</button>`}
      </div>
    </div>`;
}

function ListHeader() {
  return html`
    <div class="clip-list-header">
      <input type="search" class="clip-search" ...${text(state, 'clipSearch')} placeholder="Search notes…"
             title="Case-insensitive substring search; matches are highlighted"
             onKeyDown=${(e) => { if (e.key === 'Escape') state.clipSearch = ''; }} />
      <select class="clip-search-scope" ...${sel(settings, 'clipSearchScope')} title="Which fields the search looks at">
        ${clipSearchScopes.map((s) => html`<option value=${s.id}>${s.label}</option>`)}
      </select>
      <button class="clip-sort-btn" onClick=${() => (settings.clipSortDesc = !settings.clipSortDesc)}
              title=${settings.clipSortDesc ? 'Newest first — click to sort oldest first' : 'Oldest first — click to sort newest first'}>
        <svg class=${settings.clipSortDesc ? '' : 'clip-sort-asc'} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="12" y1="5" x2="12" y2="19"></line><polyline points="19 12 12 19 5 12"></polyline></svg>
        <span>${settings.clipSortDesc ? 'Newest first' : 'Oldest first'}</span>
      </button>
    </div>`;
}

function Thumb(props) {
  var att = props.att;
  var item = props.item;
  var img = state.clipImages[att.id];
  useEffect(() => { ensureAttachment(att); }, [att.id, img]);
  var removed = isAttachmentRemoved(att.id);
  var loaded = isBlobURL(img);
  return html`
    <div class="clip-fig">
      <div class="clip-thumb ${removed ? 'clip-thumb-removing' : ''}">
        ${loaded && html`<img src=${img} alt="" title="Open image" onClick=${() => openAttachment(item, att)} />`}
        ${(!img || img === 'loading') && html`<span class="clip-thumb-ph">…</span>`}
        ${img === 'error' && html`<span class="clip-thumb-ph clip-thumb-retry" title="Failed to load; click to retry"
                                         onClick=${() => retryAttachment(att.id)}>⚠</span>`}
        ${loaded && !props.editing && html`
          <button class="clip-thumb-dl" onClick=${() => downloadAttachment(item, att)} title="Download image">${DOWNLOAD_ICON}</button>`}
        ${props.editing && html`
          <button class="clip-thumb-del" onClick=${() => toggleRemoveAttachment(att.id)} disabled=${state.clipSubmitting}
                  title=${removed ? 'Keep image (will no longer be removed on Update)' : 'Remove image on Update'}>${removed ? '↺' : '✕'}</button>`}
      </div>
      ${props.editing ? html`
        <input type="text" class="clip-caption-input" ...${text(state.clipCaptionEdits, att.id)} maxlength="200"
               placeholder="Caption" disabled=${removed || state.clipSubmitting}
               title=${state.clipCaptionEdits[att.id] || 'Caption (optional); also used as the download file name'}
               onKeyDown=${captionKey} />` : att.caption && html`
        <div class="clip-caption" title=${att.caption}><${Segments} segs=${props.segs} /></div>`}
    </div>`;
}

// A note taller than this many text lines also gets its buttons at the top.
const TALL_NOTE_LINES = 20;

function isTallNote(el) {
  var cs = getComputedStyle(el.querySelector('.clip-text'));
  var lineHeight = parseFloat(cs.lineHeight) || 1.2 * parseFloat(cs.fontSize);
  return el.offsetHeight > TALL_NOTE_LINES * lineHeight;
}

// The browser's own menu stays available for a text selection in the note,
// images and form fields, and with Shift.
function wantsNativeMenu(e) {
  if (e.shiftKey || e.target.closest('img, input, textarea')) return true;
  var sel = window.getSelection();
  return !!sel && !sel.isCollapsed && e.currentTarget.contains(sel.anchorNode);
}

function Note(props) {
  var v = props.v;
  var item = v.item;
  var atts = item.attachments || [];
  var ref = useRef(null);
  var [tall, setTall] = useState(false);
  useEffect(() => {
    var el = ref.current;
    var ro = new ResizeObserver(() => setTall(isTallNote(el)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  function onContextMenu(e) {
    if (wantsNativeMenu(e)) return;
    e.preventDefault();
    state.clipMenu = { id: item.id, x: e.clientX, y: e.clientY };
  }
  return html`
    <div class="clip-item" ref=${ref} onContextMenu=${onContextMenu}>
      <div class="clip-meta">
        <span class="clip-head">
          ${item.source === 'outbox' && html`<span class="clip-source" title="Pushed via outbox by a local script">⇪</span>`}
          ${item.source === 'cli' && html`<span class="clip-source" title="Created via wgcli (e.g. by an agent)">${ROBOT_ICON}</span>`}
          ${item.title && html`<span class="clip-title"><${Segments} segs=${v.title} /></span>`}
        </span>
        <span class="clip-top-actions">
          ${tall && html`
            <button class="clip-action" onClick=${() => copyClip(item.data)} title="Copy to clipboard">${COPY_ICON}</button>
            <button class="clip-action" onClick=${() => props.onEdit(item)} title="Edit note"
                    disabled=${state.clipSubmitting}>${EDIT_ICON}</button>`}
          <button class="clip-delete" onClick=${() => deleteClip(item.id)} title="Delete">✕</button>
        </span>
      </div>
      <div class="clip-text"><${Segments} segs=${v.body} /></div>
      ${atts.length > 0 && html`
        <div class="clip-attachments">
          ${atts.map((att) => html`<${Thumb} key=${att.id} att=${att} item=${item} segs=${v.captions[att.id]}
                                    editing=${state.clipEditId === item.id} />`)}
        </div>`}
      <div class="clip-footer">
        <span class="clip-ts">${formatTS(item.ts)}</span>
        <button class="clip-action" onClick=${() => downloadClip(item)} title="Download note">${DOWNLOAD_ICON}</button>
        <button class="clip-action" onClick=${() => copyClip(item.data)} title="Copy to clipboard">${COPY_ICON}</button>
        <button class="clip-action" onClick=${() => props.onEdit(item)} title="Edit note"
                disabled=${state.clipSubmitting}>${EDIT_ICON}</button>
      </div>
    </div>`;
}

function Lightbox() {
  useEffect(() => {
    function onKey(e) { if (e.key === 'Escape') state.clipLightbox = null; }
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);
  var zoom = state.clipLightboxZoom;
  var lb = state.clipLightbox;
  return html`
    <div class="lightbox ${zoom ? 'lightbox-scroll' : ''}"
         onClick=${(e) => { if (e.target === e.currentTarget) state.clipLightbox = null; }}>
      <div class="lightbox-actions">
        <button class="lightbox-btn" onClick=${() => saveURL(lb.url, lb.fileName)} title=${'Download as ' + lb.fileName}>${DOWNLOAD_ICON}</button>
        <button class="lightbox-btn lightbox-close" onClick=${() => (state.clipLightbox = null)} title="Close (Esc)">✕</button>
      </div>
      <img src=${lb.url} class=${zoom ? 'lightbox-zoomed' : ''} title=${zoom ? 'Click to fit' : 'Click to zoom'}
           onClick=${(e) => { e.stopPropagation(); state.clipLightboxZoom = !zoom; }} alt="" />
      ${lb.caption && html`<div class="lightbox-caption">${lb.caption}</div>`}
    </div>`;
}

function ClipMenu(props) {
  var ref = useRef(null);
  var menu = state.clipMenu;
  var item = state.clipItems.find((it) => it.id === menu.id);
  useLayoutEffect(() => {
    var el = ref.current;
    if (!el) return;
    el.style.left = Math.max(0, Math.min(menu.x, window.innerWidth - el.offsetWidth - 4)) + 'px';
    el.style.top = Math.max(0, Math.min(menu.y, window.innerHeight - el.offsetHeight - 4)) + 'px';
    el.querySelector('button').focus();
  }, [menu]);
  useEffect(() => {
    function close() { state.clipMenu = null; }
    function onDown(e) { if (!ref.current || !ref.current.contains(e.target)) close(); }
    function onKey(e) { if (e.key === 'Escape') { e.preventDefault(); close(); } }
    window.addEventListener('mousedown', onDown, true);
    window.addEventListener('keydown', onKey);
    window.addEventListener('scroll', close, true);
    window.addEventListener('resize', close);
    window.addEventListener('blur', close);
    return () => {
      window.removeEventListener('mousedown', onDown, true);
      window.removeEventListener('keydown', onKey);
      window.removeEventListener('scroll', close, true);
      window.removeEventListener('resize', close);
      window.removeEventListener('blur', close);
    };
  }, []);
  if (!item) return null;
  function run(fn) { return () => { state.clipMenu = null; fn(); }; }
  return html`
    <div class="clip-menu" role="menu" ref=${ref} onContextMenu=${(e) => e.preventDefault()}>
      <button role="menuitem" onClick=${run(() => copyClip(item.data))}>${COPY_ICON}Copy</button>
      <button role="menuitem" onClick=${run(() => props.onEdit(item))} disabled=${state.clipSubmitting}>${EDIT_ICON}Edit</button>
      <button role="menuitem" class="clip-menu-delete" onClick=${run(() => deleteClip(item.id))}><span class="clip-menu-x">✕</span>Delete</button>
    </div>`;
}

export function ClipboardTab() {
  var textareaRef = useRef(null);
  var visible = visibleClipItems();
  function onEdit(item) {
    editClip(item);
    textareaRef.current.focus();
  }
  return html`
    <div>
      ${state.clipError && html`<div class="error">${state.clipError}</div>`}
      <${Composer} textareaRef=${textareaRef} />
      <div class="clip-list">
        ${state.clipItems.length > 0 && html`<${ListHeader} />`}
        ${visible.map((v) => html`<${Note} key=${v.item.id} v=${v} onEdit=${onEdit} />`)}
        ${!state.clipError && state.clipItems.length === 0 && html`<div class="upload-empty">No notes yet.</div>`}
        ${state.clipItems.length > 0 && visible.length === 0 && html`<div class="upload-empty">No notes match.</div>`}
      </div>
      ${state.clipLightbox && html`<${Lightbox} />`}
      ${state.clipMenu && html`<${ClipMenu} onEdit=${onEdit} />`}
    </div>`;
}
