import { html } from './html.js';
import { state } from '../store.js';
import { enterDir, navigateTo, downloadFile } from '../lib/download.js';
import { formatSize, formatTSAt, utcOffsetLabel, currentUTCOffset } from '../lib/util.js';

// TrashIcon is the delete button's glyph; stroke inherits the button color.
function TrashIcon() {
  return html`
    <svg class="trash-icon" viewBox="0 0 24 24" width="15" height="15" fill="none"
         stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d="M4 7h16" />
      <path d="M10 4h4a1.5 1.5 0 0 1 1.5 1.5V7h-7V5.5A1.5 1.5 0 0 1 10 4z" />
      <path d="M6 7h12v10a3 3 0 0 1-3 3H9a3 3 0 0 1-3-3V7z" />
      <path d="M10 11v5M14 11v5" />
    </svg>`;
}

function Breadcrumb(props) {
  var root = props.root;
  return html`
    <nav class="breadcrumb">
      <span class="crumb" onClick=${() => navigateTo(root, -1)}>root</span>
      ${state.browse[root].segments.map((seg, i) => html`
        <span key=${i}><span class="separator">/</span><span class="crumb" onClick=${() => navigateTo(root, i)}>${seg}</span></span>`)}
    </nav>`;
}

// FileRow is one listing row. onOpen (optional) makes it clickable; onDelete
// (optional) adds a delete button, which confirms through deleteUploadEntry.
export function FileRow(props) {
  var entry = props.entry;
  var onDelete = props.onDelete;
  return html`
    <tr class=${'entry ' + (entry.type === 'd' ? 'dir' : 'file')}
        onClick=${props.onOpen ? () => props.onOpen(entry) : undefined}>
      <td><span class="icon">${entry.type === 'd' ? '📁' : '📄'}</span><span>${entry.name}</span></td>
      <td class="col-mtime">${entry.mtime ? formatTSAt(entry.mtime, props.off) : ''}</td>
      <td class="col-size">${entry.type === 'f' ? formatSize(entry.size) : ''}</td>
      ${onDelete && html`
        <td class="col-actions">
          <button class="clip-delete del-btn" title=${'Delete ' + entry.name}
                  onClick=${(e) => { e.stopPropagation(); onDelete(entry); }}><${TrashIcon} /></button>
        </td>`}
    </tr>`;
}

// FileBrowser lists one root (dl or ul); clicking a file downloads it.
// props.actions renders next to the breadcrumb; props.onDelete (ul only)
// adds a per-row delete button.
export function FileBrowser(props) {
  var root = props.root;
  var b = state.browse[root];
  var off = currentUTCOffset();
  var onDelete = props.onDelete;
  return html`
    <div>
      <div class="browser-bar">
        <${Breadcrumb} root=${root} />
        ${props.actions}
      </div>
      ${!b.error && html`
        <table>
          <thead>
            <tr><th>Name</th><th class="col-mtime">${'Modified (' + utcOffsetLabel(off) + ')'}</th><th class="col-size">Size</th>${onDelete && html`<th class="col-actions"></th>`}</tr>
          </thead>
          <tbody>
            ${b.segments.length > 0 && html`
              <tr class="entry dir" onClick=${() => navigateTo(root, b.segments.length - 2)}>
                <td><span class="icon">📁</span>..</td><td></td><td></td>${onDelete && html`<td></td>`}
              </tr>`}
            ${b.entries.map((entry) => html`
              <${FileRow} key=${entry.name} entry=${entry} off=${off}
                onOpen=${(en) => (en.type === 'd' ? enterDir(root, en.name) : downloadFile(root, en))}
                onDelete=${onDelete} />`)}
          </tbody>
        </table>`}
    </div>`;
}
