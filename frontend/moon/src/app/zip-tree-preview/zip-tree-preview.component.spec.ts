import { CommonModule } from '@angular/common';
import { A11yModule } from '@angular/cdk/a11y';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MatButtonModule } from '@angular/material/button';
import { MAT_DIALOG_DATA, MatDialog, MatDialogModule, MatDialogRef } from '@angular/material/dialog';
import { MatInputModule } from '@angular/material/input';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTooltipModule } from '@angular/material/tooltip';
import { MatTreeModule } from '@angular/material/tree';
import { NoopAnimationsModule } from '@angular/platform-browser/animations';
import { of, Subject, throwError } from 'rxjs';
import { Resp } from 'src/common/resp';
import {
  ZipTreePreview,
  ZipTreeNode,
  ZIP_TREE_TRUNCATED_BY_DEPTH,
  ZIP_TREE_TRUNCATED_BY_ENTRIES,
} from 'src/common/zip-tree';
import { FileInfoService } from '../file-info.service';
import { I18n } from '../i18n.service';
import { ImageViewerComponent } from '../image-viewer/image-viewer.component';
import { NavigationService } from '../navigation.service';
import { NavType } from '../routes';
import { TrlPipe } from '../trl.pipe';
import {
  ZipTreePreviewComponent,
  ZipTreePreviewData,
} from './zip-tree-preview.component';

function folder(name: string, children: ZipTreeNode[] = []): ZipTreeNode {
  return { name, dir: true, children };
}

function file(
  name: string,
  size: number,
  index = 0,
  encrypted = false
): ZipTreeNode {
  const node: ZipTreeNode = { name, dir: false, index, size };
  if (encrypted) {
    node.encrypted = true;
  }
  return node;
}

function preview(
  children: ZipTreeNode[],
  extra: Partial<ZipTreePreview> = {}
): ZipTreePreview {
  return {
    tree: folder('', children),
    truncated: false,
    truncatedReasons: [],
    includedEntries: 0,
    ...extra,
  };
}

describe('ZipTreePreviewComponent', () => {
  let fixture: ComponentFixture<ZipTreePreviewComponent>;
  let component: ZipTreePreviewComponent;
  let dialogData: ZipTreePreviewData;
  let fileService: { mintZipEntryToken: jasmine.Spy };
  let snackBar: { open: jasmine.Spy };
  let dialog: { open: jasmine.Spy };
  let nav: { navigateTo: jasmine.Spy };
  let dialogRef: { close: jasmine.Spy };
  let openSpy: jasmine.Spy;

  beforeEach(() => {
    fileService = {
      mintZipEntryToken: jasmine
        .createSpy('mintZipEntryToken')
        .and.returnValue(of({ error: false, msg: '', data: 'entry-token' })),
    };
    snackBar = { open: jasmine.createSpy('open') };
    dialog = { open: jasmine.createSpy('open').and.returnValue({}) };
    nav = { navigateTo: jasmine.createSpy('navigateTo') };
    dialogRef = { close: jasmine.createSpy('close') };
    openSpy = spyOn(window, 'open').and.stub();

    TestBed.configureTestingModule({
      declarations: [ZipTreePreviewComponent, TrlPipe],
      imports: [
        CommonModule,
        A11yModule,
        NoopAnimationsModule,
        MatButtonModule,
        MatDialogModule,
        MatInputModule,
        MatTooltipModule,
        MatTreeModule,
      ],
      providers: [
        { provide: MatDialogRef, useValue: dialogRef },
        { provide: MAT_DIALOG_DATA, useFactory: () => dialogData },
        { provide: MatDialog, useValue: dialog },
        { provide: NavigationService, useValue: nav },
        { provide: FileInfoService, useValue: fileService },
        { provide: MatSnackBar, useValue: snackBar },
        {
          provide: I18n,
          useValue: {
            trl: (mod: string, key: string, ...args: any[]) =>
              args.length ? `${key} ${args.join(' ')}` : key,
          },
        },
      ],
    });
  });

  /** The archive every test previews; the download tests rely on its key. */
  function open(data: { name: string; preview: ZipTreePreview }): void {
    dialogData = { fileKey: 'zip-1', ...data };
    fixture = TestBed.createComponent(ZipTreePreviewComponent);
    component = fixture.componentInstance;
    fixture.detectChanges();
  }

  /** The rows the user can see: a collapsed folder keeps its subtree in the DOM. */
  function rows(): HTMLElement[] {
    return (
      Array.from(
        fixture.nativeElement.querySelectorAll('.zip-tree-row')
      ) as HTMLElement[]
    ).filter((row) => row.getClientRects().length > 0);
  }

  function rowTexts(): string[] {
    return rows().map((row) =>
      (row.querySelector('.zip-tree-name') as HTMLElement).textContent.trim()
    );
  }

  function rowNamed(name: string): HTMLElement {
    return rows().find(
      (row) =>
        (row.querySelector('.zip-tree-name') as HTMLElement).textContent.trim() ===
        name
    );
  }

  function toggleNamed(name: string): HTMLButtonElement {
    return rowNamed(name).querySelector(
      'button.zip-tree-toggle'
    ) as HTMLButtonElement;
  }

  /** Every visible row shown under that name: an archive can list two. */
  function rowsNamed(name: string): HTMLElement[] {
    return rows().filter(
      (row) =>
        (row.querySelector('.zip-tree-name') as HTMLElement).textContent.trim() ===
        name
    );
  }

  /** The tree node carries the role and the selection state, so it is the row's identity. */
  function nodeOf(row: HTMLElement): HTMLElement {
    return row.closest('mat-tree-node, mat-nested-tree-node') as HTMLElement;
  }

  function isSelected(row: HTMLElement): boolean {
    return nodeOf(row)?.getAttribute('aria-selected') === 'true';
  }

  function selectedRows(): HTMLElement[] {
    return rows().filter((row) => isSelected(row));
  }

  function downloadButton(): HTMLButtonElement {
    return fixture.nativeElement.querySelector(
      'button.zip-tree-download'
    ) as HTMLButtonElement;
  }

  function previewButton(): HTMLButtonElement {
    return fixture.nativeElement.querySelector(
      'button.zip-tree-preview'
    ) as HTMLButtonElement;
  }

  function pressKey(row: HTMLElement, key: string): void {
    nodeOf(row).dispatchEvent(new KeyboardEvent('keydown', { key }));
    fixture.detectChanges();
  }

  function prompt(): HTMLElement {
    return fixture.nativeElement.querySelector(
      '.zip-password-prompt'
    ) as HTMLElement;
  }

  function passwordInput(): HTMLInputElement {
    return fixture.nativeElement.querySelector(
      '.zip-password-prompt input'
    ) as HTMLInputElement;
  }

  function typePassword(value: string): void {
    const input = passwordInput();
    input.value = value;
    input.dispatchEvent(new Event('input'));
  }

  function confirmButton(): HTMLButtonElement {
    return fixture.nativeElement.querySelector(
      'button.zip-password-confirm'
    ) as HTMLButtonElement;
  }

  function cancelButton(): HTMLButtonElement {
    return fixture.nativeElement.querySelector(
      'button.zip-password-cancel'
    ) as HTMLButtonElement;
  }

  /** Select the row and click Download, then let the prompt render. */
  function askPasswordFor(name: string): void {
    rowNamed(name).click();
    fixture.detectChanges();
    downloadButton().click();
    fixture.detectChanges();
  }

  it('shows each top-level folder and file by name', () => {
    open({
      name: 'photos.zip',
      preview: preview([folder('album'), file('readme.txt', 2048)]),
    });

    expect(rowTexts()).toEqual(['album', 'readme.txt']);
  });

  it('shows a file size with the app size formatter and no size on a folder', () => {
    open({
      name: 'photos.zip',
      preview: preview([folder('album'), file('readme.txt', 2048)]),
    });

    const fileRow = rowNamed('readme.txt');
    expect(
      (fileRow.querySelector('.zip-tree-size') as HTMLElement).textContent.trim()
    ).toBe('2.0 kb');
    expect(rowNamed('album').querySelector('.zip-tree-size')).toBeNull();
  });

  it('shows a missing size as zero', () => {
    // a zero-byte file omits size from the payload
    open({
      name: 'photos.zip',
      preview: preview([{ name: 'empty.txt', dir: false }]),
    });

    expect(
      (rowNamed('empty.txt').querySelector('.zip-tree-size') as HTMLElement)
        .textContent.trim()
    ).toBe('0.0 kb');
  });

  it('marks folders and files with the app icons', () => {
    open({
      name: 'photos.zip',
      preview: preview([folder('album'), file('readme.txt', 10)]),
    });

    expect(
      rowNamed('album').querySelector('i.bi-folder-fill, i.bi-folder2-open')
    ).not.toBeNull();
    expect(rowNamed('readme.txt').querySelector('i.bi-file-text')).not.toBeNull();
  });

  it('starts top-level folders expanded and deeper folders collapsed', () => {
    open({
      name: 'photos.zip',
      preview: preview([
        folder('top', [folder('deeper', [file('hidden.txt', 1)]), file('shown.txt', 2)]),
      ]),
    });

    expect(rowTexts()).toEqual(['top', 'deeper', 'shown.txt']);
  });

  it('opens a deeper folder on its toggle', () => {
    open({
      name: 'photos.zip',
      preview: preview([
        folder('top', [folder('deeper', [file('hidden.txt', 1)]), file('shown.txt', 2)]),
      ]),
    });

    toggleNamed('deeper').click();
    fixture.detectChanges();

    expect(rowTexts()).toEqual(['top', 'deeper', 'hidden.txt', 'shown.txt']);
  });

  it('names the cause of a truncated tree', () => {
    open({
      name: 'huge.zip',
      preview: preview([file('a.bin', 1)], {
        truncated: true,
        truncatedReasons: [ZIP_TREE_TRUNCATED_BY_DEPTH, ZIP_TREE_TRUNCATED_BY_ENTRIES],
        includedEntries: 1,
      }),
    });

    const notice = fixture.nativeElement.querySelector(
      '.zip-tree-truncated'
    ) as HTMLElement;
    expect(notice).not.toBeNull();
    expect(notice.textContent).toContain('truncatedTitle');
    expect(notice.textContent).toContain('truncatedDepth');
    expect(notice.textContent).toContain('truncatedEntries');
  });

  it('names only the cause the server reported', () => {
    open({
      name: 'deep.zip',
      preview: preview([file('a.bin', 1)], {
        truncated: true,
        truncatedReasons: [ZIP_TREE_TRUNCATED_BY_DEPTH],
        includedEntries: 1,
      }),
    });

    const notice = fixture.nativeElement.querySelector(
      '.zip-tree-truncated'
    ) as HTMLElement;
    expect(notice.textContent).toContain('truncatedDepth');
    expect(notice.textContent).not.toContain('truncatedEntries');
  });

  it('shows no cut notice for a complete tree', () => {
    open({
      name: 'small.zip',
      preview: preview([file('a.bin', 1)], { includedEntries: 1 }),
    });

    expect(fixture.nativeElement.querySelector('.zip-tree-truncated')).toBeNull();
  });

  it('shows an empty state for an archive with no entries', () => {
    open({ name: 'empty.zip', preview: preview([]) });

    const empty = fixture.nativeElement.querySelector(
      '.zip-tree-empty'
    ) as HTMLElement;
    expect(empty.textContent).toContain('emptyTitle');
    expect(empty.textContent).toContain('emptyHint');
    expect(fixture.nativeElement.querySelector('mat-tree')).toBeNull();
  });

  it('renders a crafted entry name as text, never as markup', () => {
    const crafted = '<img src="x" onerror="alert(1)">.txt';
    open({ name: 'evil.zip', preview: preview([file(crafted, 1)]) });

    expect(rowNamed(crafted)).toBeDefined();
    expect(
      (rowNamed(crafted).querySelector('.zip-tree-name') as HTMLElement)
        .querySelector('img')
    ).toBeNull();
  });

  it('titles the dialog with the archive name and counts the entries shown', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048)], { includedEntries: 1 }),
    });

    const title = fixture.nativeElement.querySelector(
      '.zip-tree-title'
    ) as HTMLElement;
    expect(title.textContent).toContain('photos.zip');
    expect(
      (fixture.nativeElement.querySelector('.zip-tree-meta') as HTMLElement)
        .textContent
    ).toContain('count 1');
  });

  it('selects and highlights the clicked file row, and only that row', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 3), file('notes.txt', 10, 4)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();

    expect(selectedRows()).toEqual([rowNamed('readme.txt')]);
    expect(isSelected(rowNamed('readme.txt'))).toBeTrue();
    expect(isSelected(rowNamed('notes.txt'))).toBeFalse();
    expect(rowNamed('readme.txt').classList).toContain(
      'zip-tree-row-selected'
    );
    expect(rowNamed('notes.txt').classList).not.toContain(
      'zip-tree-row-selected'
    );
  });

  it('clears the selection when the selected row is clicked again', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 3)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();
    rowNamed('readme.txt').click();
    fixture.detectChanges();

    expect(selectedRows()).toEqual([]);
    expect(isSelected(rowNamed('readme.txt'))).toBeFalse();
    expect(downloadButton().disabled).toBeTrue();
  });

  it('still toggles a folder on click and never selects it', () => {
    open({
      name: 'photos.zip',
      preview: preview([
        folder('top', [folder('deeper', [file('hidden.txt', 1, 0)])]),
        file('shown.txt', 2, 1),
      ]),
    });

    toggleNamed('deeper').click();
    fixture.detectChanges();

    expect(rowTexts()).toEqual(['top', 'deeper', 'hidden.txt', 'shown.txt']);
    expect(selectedRows()).toEqual([]);
    expect(downloadButton().disabled).toBeTrue();
  });

  it('disables Download until a file row is selected', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 3)]),
    });

    expect(downloadButton().disabled).toBeTrue();

    rowNamed('readme.txt').click();
    fixture.detectChanges();

    expect(downloadButton().disabled).toBeFalse();
  });

  it('never announces an empty folder as a selectable entry', () => {
    open({
      name: 'photos.zip',
      preview: preview([folder('empty'), file('readme.txt', 2048, 0)]),
    });

    const emptyFolder = nodeOf(rowNamed('empty'));
    expect(emptyFolder.getAttribute('aria-selected')).toBeNull();
    expect(emptyFolder.getAttribute('aria-label')).toBeNull();
    expect(emptyFolder.getAttribute('tabindex')).toBeNull();

    // a file row still carries both, so the gate only silences folders
    const fileNode = nodeOf(rowNamed('readme.txt'));
    expect(fileNode.getAttribute('aria-selected')).toBe('false');
    expect(fileNode.getAttribute('aria-label')).toContain('readme.txt');
  });

  it('selects a file row with Enter and with Space', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 3), file('notes.txt', 10, 4)]),
    });

    const readme = rowNamed('readme.txt');
    expect(nodeOf(readme).getAttribute('tabindex')).toBe('0');

    pressKey(readme, 'Enter');
    expect(isSelected(readme)).toBeTrue();

    pressKey(rowNamed('notes.txt'), ' ');
    expect(selectedRows()).toEqual([rowNamed('notes.txt')]);
    expect(isSelected(readme)).toBeFalse();
  });

  it('mints a key for the selected entry and downloads it in this page', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: false, msg: '', data: 'token/1' })
    );
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 6)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();
    downloadButton().click();

    // a plain row carries no password; the request body is asserted in
    // file-info.service.spec.ts
    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      6,
      undefined
    );
    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=token%2F1', '_parent'],
    ]);
  });

  it('shows a refused mint in the snackbar, navigates nowhere and keeps the selection', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: true, msg: 'not permitted' })
    );
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 6)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();
    downloadButton().click();

    expect(snackBar.open).toHaveBeenCalledWith('not permitted', 'ok', {
      duration: 6000,
    });
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('readme.txt'))).toBeTrue();
    expect(downloadButton().disabled).toBeFalse();
  });

  it('shows a failed mint request in the snackbar, navigates nowhere and downloads nothing', () => {
    fileService.mintZipEntryToken.and.returnValue(
      throwError(new Error('mint failed'))
    );
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 6)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();
    downloadButton().click();

    expect(snackBar.open).toHaveBeenCalledWith('downloadFailed', 'ok', {
      duration: 6000,
    });
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('readme.txt'))).toBeTrue();
  });

  it('selects each of two entries sharing a path and sends its own index', () => {
    open({
      name: 'dup.zip',
      preview: preview([file('dup.txt', 1, 2), file('dup.txt', 1, 9)]),
    });

    const [first, second] = rowsNamed('dup.txt');
    expect(rowsNamed('dup.txt').length).toBe(2);

    first.click();
    fixture.detectChanges();
    downloadButton().click();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      2,
      undefined
    );
    expect(isSelected(first)).toBeTrue();
    expect(isSelected(second)).toBeFalse();

    second.click();
    fixture.detectChanges();
    downloadButton().click();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      9,
      undefined
    );
    expect(isSelected(second)).toBeTrue();
    expect(isSelected(first)).toBeFalse();
  });

  it('marks an encrypted entry with a labelled lock and nothing else', () => {
    open({
      name: 'mixed.zip',
      preview: preview([
        folder('album', [file('inside.txt', 1, 2)]),
        file('secret.txt', 10, 0, true),
        file('plain.txt', 10, 1),
      ]),
    });

    const lock = rowNamed('secret.txt').querySelector(
      '.zip-tree-lock'
    ) as HTMLElement;
    expect(lock).not.toBeNull();
    expect(lock.getAttribute('aria-label')).toBe('encryptedEntry');
    expect(lock.querySelector('i.bi-lock-fill')).not.toBeNull();
    expect(rowNamed('plain.txt').querySelector('.zip-tree-lock')).toBeNull();
    expect(rowNamed('album').querySelector('.zip-tree-lock')).toBeNull();
    expect(rowNamed('inside.txt').querySelector('.zip-tree-lock')).toBeNull();
  });

  it('keeps an encrypted row selectable', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 3, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();

    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
    expect(downloadButton().disabled).toBeFalse();
  });

  it('disables Preview until a file row is selected', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 3)]),
    });

    expect(previewButton().disabled).toBeTrue();

    rowNamed('readme.txt').click();
    fixture.detectChanges();

    expect(previewButton().disabled).toBeFalse();
  });

  it('keeps Preview disabled for a folder', () => {
    open({
      name: 'photos.zip',
      preview: preview([folder('album', [file('inside.txt', 1, 2)])]),
    });

    rowNamed('album').click();
    fixture.detectChanges();

    expect(selectedRows()).toEqual([]);
    expect(previewButton().disabled).toBeTrue();
  });

  it('disables Preview for a video entry and for an entry with no previewable suffix', () => {
    open({
      name: 'mixed.zip',
      preview: preview([file('clip.mp4', 10, 2), file('blob.bin', 10, 3)]),
    });

    rowNamed('clip.mp4').click();
    fixture.detectChanges();

    expect(isSelected(rowNamed('clip.mp4'))).toBeTrue();
    expect(previewButton().disabled).toBeTrue();

    rowNamed('blob.bin').click();
    fixture.detectChanges();

    expect(isSelected(rowNamed('blob.bin'))).toBeTrue();
    expect(previewButton().disabled).toBeTrue();
  });

  it('enables Preview for an image, PDF, text, HTML and Word entry', () => {
    open({
      name: 'mixed.zip',
      preview: preview([
        file('photo.png', 10, 1),
        file('manual.pdf', 10, 2),
        file('readme.txt', 10, 3),
        file('page.html', 10, 4),
        file('report.docx', 10, 5),
      ]),
    });

    ['photo.png', 'manual.pdf', 'readme.txt', 'page.html', 'report.docx'].forEach(
      (name) => {
        rowNamed(name).click();
        fixture.detectChanges();

        expect(previewButton().disabled)
          .withContext(name)
          .toBeFalse();
      }
    );
  });

  it('previews an image entry over the tree with the entry basename and that entry\'s bytes', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: false, msg: '', data: 'token/2' })
    );
    open({
      name: 'photos.zip',
      preview: preview([file('shot.PNG', 1024, 7)]),
    });

    rowNamed('shot.PNG').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      7,
      undefined
    );
    expect(dialog.open.calls.mostRecent().args[0]).toBe(ImageViewerComponent);
    expect(dialog.open.calls.mostRecent().args[1].data).toEqual({
      name: 'shot.PNG',
      url: 'fstore/file/raw?key=token%2F2',
      rotate: false,
    });
    expect(dialogRef.close).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('shot.PNG'))).toBeTrue();
  });

  it('previews an encrypted image entry over the tree and keeps the tree open', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: false, msg: '', data: 'token/2' })
    );
    open({
      name: 'secret.zip',
      preview: preview([file('shot.PNG', 1024, 7, true)]),
    });

    rowNamed('shot.PNG').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();
    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      7,
      's3cret'
    );
    expect(dialog.open.calls.mostRecent().args[0]).toBe(ImageViewerComponent);
    expect(dialog.open.calls.mostRecent().args[1].data).toEqual({
      name: 'shot.PNG',
      url: 'fstore/file/raw?key=token%2F2',
      rotate: false,
    });
    expect(dialogRef.close).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(prompt()).toBeNull();

    // the prompt reopens empty: the password outlived nothing
    downloadButton().click();
    fixture.detectChanges();
    expect(passwordInput().value).toBe('');
  });

  [
    { label: 'PDF', name: 'manual.pdf', type: NavType.PDF_VIEWER, uuid: true },
    { label: 'text', name: 'readme.txt', type: NavType.TXT_VIEWER, uuid: true },
    {
      label: 'web page',
      name: 'page.html',
      type: NavType.WEBPAGE_VIEWER,
      uuid: true,
    },
    { label: 'Word', name: 'report.docx', type: NavType.DOCX_VIEWER, uuid: false },
  ].forEach(({ label, name, type, uuid }) => {
    [false, true].forEach((encrypted) => {
      const entry = encrypted ? 'an encrypted' : 'a';
      it(`opens ${entry} ${label} entry in its viewer with its basename and bytes`, () => {
        fileService.mintZipEntryToken.and.returnValue(
          of({ error: false, msg: '', data: 'token/2' })
        );
        open({
          name: 'mixed.zip',
          preview: preview([file(name, 1024, 4, encrypted)]),
        });

        rowNamed(name).click();
        fixture.detectChanges();
        previewButton().click();
        fixture.detectChanges();

        if (encrypted) {
          expect(prompt()).not.toBeNull();
          expect(confirmButton().textContent.trim()).toBe('preview');
          typePassword('s3cret');
          confirmButton().click();
          fixture.detectChanges();
        }

        expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
          'zip-1',
          4,
          encrypted ? 's3cret' : undefined
        );
        expect(dialogRef.close).toHaveBeenCalledTimes(1);
        const [target, params] = nav.navigateTo.calls.mostRecent().args;
        expect(target).toBe(type);
        expect(params.length).toBe(1);
        expect(params[0].name).toBe(name);
        expect(params[0].url).toBe('fstore/file/raw?key=token%2F2');
        // the PDF viewer keeps a page per entry; the Word viewer keeps none
        if (uuid) {
          expect(params[0].uuid).toContain('zip-1');
          expect(params[0].uuid).toContain('4');
        } else {
          expect(params[0].uuid).toBeUndefined();
        }
        if (encrypted) {
          expect(prompt()).toBeNull();
        }
        expect(openSpy).not.toHaveBeenCalled();
        expect(dialog.open).not.toHaveBeenCalled();
      });
    });
  });

  it('closes the tree before it opens a viewer route', () => {
    const order: string[] = [];
    dialogRef.close.and.callFake(() => order.push('close'));
    nav.navigateTo.and.callFake(() => order.push('navigate'));
    open({
      name: 'photos.zip',
      preview: preview([file('manual.pdf', 1024, 4)]),
    });

    rowNamed('manual.pdf').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(order).toEqual(['close', 'navigate']);
  });

  it('mints once and opens one image viewer when Preview is clicked twice', () => {
    const pendingMint = new Subject<Resp<string>>();
    fileService.mintZipEntryToken.and.returnValue(pendingMint.asObservable());
    open({
      name: 'photos.zip',
      preview: preview([file('shot.png', 1024, 7)]),
    });

    rowNamed('shot.png').click();
    fixture.detectChanges();
    previewButton().click();
    previewButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledTimes(1);
    expect(previewButton().disabled).toBeTrue();
    expect(downloadButton().disabled).toBeTrue();
    expect(dialog.open).not.toHaveBeenCalled();

    pendingMint.next({ error: false, msg: '', data: 'entry-token' });
    fixture.detectChanges();

    expect(dialog.open).toHaveBeenCalledTimes(1);
    expect(dialog.open.calls.mostRecent().args[1].data).toEqual({
      name: 'shot.png',
      url: 'fstore/file/raw?key=entry-token',
      rotate: false,
    });
    expect(dialogRef.close).not.toHaveBeenCalled();
  });

  it('mints once and navigates once when Preview is clicked twice', () => {
    const pendingMint = new Subject<Resp<string>>();
    fileService.mintZipEntryToken.and.returnValue(pendingMint.asObservable());
    open({
      name: 'photos.zip',
      preview: preview([file('manual.pdf', 1024, 4)]),
    });

    rowNamed('manual.pdf').click();
    fixture.detectChanges();
    previewButton().click();
    previewButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledTimes(1);
    expect(nav.navigateTo).not.toHaveBeenCalled();

    pendingMint.next({ error: false, msg: '', data: 'entry-token' });
    fixture.detectChanges();

    expect(nav.navigateTo).toHaveBeenCalledTimes(1);
    expect(dialogRef.close).toHaveBeenCalledTimes(1);
    expect(openSpy).not.toHaveBeenCalled();
  });

  it('shows a refused preview mint in the snackbar, opens no viewer and keeps the selection', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: true, msg: 'ZIP_ENTRY_NOT_FOUND', data: null })
    );
    open({
      name: 'photos.zip',
      preview: preview([file('manual.pdf', 1024, 4)]),
    });

    rowNamed('manual.pdf').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(snackBar.open).toHaveBeenCalledWith('ZIP_ENTRY_NOT_FOUND', 'ok', {
      duration: 6000,
    });
    expect(dialogRef.close).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialog.open).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('manual.pdf'))).toBeTrue();
    expect(previewButton().disabled).toBeFalse();
  });

  it('shows a failed preview request in the snackbar and opens no viewer', () => {
    fileService.mintZipEntryToken.and.returnValue(
      throwError(new Error('mint failed'))
    );
    open({
      name: 'photos.zip',
      preview: preview([file('shot.png', 1024, 4)]),
    });

    rowNamed('shot.png').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(snackBar.open).toHaveBeenCalledWith('previewFailed', 'ok', {
      duration: 6000,
    });
    expect(dialog.open).not.toHaveBeenCalled();
    expect(dialogRef.close).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('shot.png'))).toBeTrue();
  });

  it('previews each of two entries sharing a basename with its own bytes and identity', () => {
    open({
      name: 'dup.zip',
      preview: preview([file('dup.txt', 1, 2), file('dup.txt', 1, 9)]),
    });

    const [first, second] = rowsNamed('dup.txt');
    first.click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      2,
      undefined
    );
    const firstParams = nav.navigateTo.calls.mostRecent().args[1][0];
    expect(firstParams.name).toBe('dup.txt');
    expect(firstParams.uuid).toContain('zip-1');
    expect(firstParams.uuid).toContain('2');

    second.click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      9,
      undefined
    );
    const secondParams = nav.navigateTo.calls.mostRecent().args[1][0];
    expect(secondParams.name).toBe('dup.txt');
    expect(secondParams.uuid).toContain('zip-1');
    expect(secondParams.uuid).toContain('9');
    expect(secondParams.uuid).not.toBe(firstParams.uuid);
    expect(isSelected(second)).toBeTrue();
    expect(isSelected(first)).toBeFalse();
  });

  it('asks for the password on an encrypted row instead of downloading it', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 3, true)]),
    });

    askPasswordFor('secret.txt');

    expect(prompt()).not.toBeNull();
    expect(passwordInput().type).toBe('password');
    expect(openSpy).not.toHaveBeenCalled();
    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('asks for the password on Preview and confirms with Preview', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();

    expect(prompt()).not.toBeNull();
    expect(confirmButton().textContent.trim()).toBe('preview');
    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialogRef.close).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('previews an encrypted entry only after its password is accepted', () => {
    const minting = new Subject<Resp<string>>();
    fileService.mintZipEntryToken.and.returnValue(minting.asObservable());
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();
    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      6,
      's3cret'
    );
    expect(passwordInput().value).toBe('');
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialogRef.close).not.toHaveBeenCalled();

    minting.next({ error: false, msg: '', data: 'entry-token' });
    fixture.detectChanges();

    expect(nav.navigateTo).toHaveBeenCalledWith(NavType.TXT_VIEWER, [
      {
        name: 'secret.txt',
        url: 'fstore/file/raw?key=entry-token',
        uuid: jasmine.any(String),
      },
    ]);
    expect(prompt()).toBeNull();
  });

  it('keeps a refused preview password in the prompt, wipes the field and opens nothing', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: true, msg: 'ZIP_ENTRY_BAD_PASSWORD', data: null })
    );
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();
    typePassword('wrong');
    confirmButton().click();
    fixture.detectChanges();

    expect(prompt()).not.toBeNull();
    expect(prompt().textContent).toContain('ZIP_ENTRY_BAD_PASSWORD');
    expect(passwordInput().value).toBe('');
    expect(snackBar.open).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialog.open).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('cancels a preview prompt with no request and no viewer', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();
    typePassword('typed');
    cancelButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(prompt()).toBeNull();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialog.open).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('cancels a preview prompt on Escape, requesting nothing and opening no viewer', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    rowNamed('secret.txt').click();
    fixture.detectChanges();
    previewButton().click();
    fixture.detectChanges();
    typePassword('typed');
    passwordInput().dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
    );
    fixture.detectChanges();

    expect(prompt()).toBeNull();
    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(nav.navigateTo).not.toHaveBeenCalled();
    expect(dialog.open).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('focuses the password field when the prompt opens', async () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 3, true)]),
    });

    askPasswordFor('secret.txt');
    await fixture.whenStable();

    expect(document.activeElement).toBe(passwordInput());
  });

  it('downloads a plain row with no prompt', () => {
    open({
      name: 'photos.zip',
      preview: preview([file('readme.txt', 2048, 6)]),
    });

    rowNamed('readme.txt').click();
    fixture.detectChanges();
    downloadButton().click();
    fixture.detectChanges();

    expect(prompt()).toBeNull();
    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      6,
      undefined
    );
    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=entry-token', '_parent'],
    ]);
  });

  it('sends the typed password and downloads it in this page on success', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      6,
      's3cret'
    );
    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=entry-token', '_parent'],
    ]);
    expect(prompt()).toBeNull();
  });

  it('labels the download prompt\'s confirm Download and saves in the page', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');

    expect(confirmButton().textContent.trim()).toBe('download');

    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith(
      'zip-1',
      6,
      's3cret'
    );
    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=entry-token', '_parent'],
    ]);
    expect(prompt()).toBeNull();
  });

  it('clears the field as the request is handed off and navigates only after a successful mint', () => {
    const minting = new Subject<Resp<string>>();
    fileService.mintZipEntryToken.and.returnValue(minting.asObservable());
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    // handed off: the field is wiped while the mint is still in flight
    expect(passwordInput().value).toBe('');
    expect(openSpy).not.toHaveBeenCalled();

    minting.next({ error: false, msg: '', data: 'entry-token' });
    fixture.detectChanges();

    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=entry-token', '_parent'],
    ]);
  });

  it('sends one request when Enter is pressed twice while the mint is in flight', () => {
    const pendingMint = new Subject<Resp<string>>();
    fileService.mintZipEntryToken.and.returnValue(pendingMint.asObservable());
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    const pressEnter = (): void => {
      passwordInput().dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })
      );
      fixture.detectChanges();
    };

    askPasswordFor('secret.txt');
    typePassword('s3cret');
    pressEnter();
    pressEnter();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledTimes(1);
    expect(openSpy).not.toHaveBeenCalled();
    expect(confirmButton().disabled).toBeTrue();

    pendingMint.next({ error: false, msg: '', data: 'entry-token' });
    fixture.detectChanges();

    expect(openSpy.calls.allArgs()).toEqual([
      ['fstore/file/raw?key=entry-token', '_parent'],
    ]);
  });

  it('shows a refused mint in the prompt, navigates nowhere and retries with the selection kept', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: true, msg: 'ZIP_ENTRY_BAD_PASSWORD', data: null })
    );
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('wrong');
    confirmButton().click();
    fixture.detectChanges();

    expect(openSpy).not.toHaveBeenCalled();
    expect(prompt()).not.toBeNull();
    expect(prompt().textContent).toContain('ZIP_ENTRY_BAD_PASSWORD');
    expect(passwordInput().value).toBe('');
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();

    // the retry happens in the same prompt, from an empty field
    typePassword('right');
    confirmButton().click();
    expect(fileService.mintZipEntryToken.calls.mostRecent().args).toEqual([
      'zip-1',
      6,
      'right',
    ]);
  });

  it('sends no password for an empty field and shows the refusal in the prompt', () => {
    fileService.mintZipEntryToken.and.returnValue(
      of({ error: true, msg: 'ZIP_ENTRY_PASSWORD_REQUIRED', data: null })
    );
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    confirmButton().click();
    fixture.detectChanges();

    // an empty field still mints; the service drops the empty password from
    // the request body, so the server answers password-required
    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith('zip-1', 6, '');
    expect(openSpy).not.toHaveBeenCalled();
    expect(prompt().textContent).toContain('ZIP_ENTRY_PASSWORD_REQUIRED');
    expect(snackBar.open).not.toHaveBeenCalled();
  });

  it('shows a failed mint request in the prompt rather than the snackbar', () => {
    fileService.mintZipEntryToken.and.returnValue(
      throwError(new Error('mint failed'))
    );
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('s3cret');
    confirmButton().click();
    fixture.detectChanges();

    expect(openSpy).not.toHaveBeenCalled();
    expect(prompt().textContent).toContain('downloadFailed');
    expect(snackBar.open).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();
  });

  it('cancels a prompt with no request and no navigation, and reopens it empty', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('typed');
    cancelButton().click();
    fixture.detectChanges();

    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(prompt()).toBeNull();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();

    downloadButton().click();
    fixture.detectChanges();

    expect(passwordInput().value).toBe('');
  });

  it('closes the prompt and wipes the field on Escape, and reopens it empty', () => {
    open({
      name: 'secret.zip',
      preview: preview([file('secret.txt', 10, 6, true)]),
    });

    askPasswordFor('secret.txt');
    typePassword('typed');
    passwordInput().dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
    );
    fixture.detectChanges();

    expect(prompt()).toBeNull();
    expect(fileService.mintZipEntryToken).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(isSelected(rowNamed('secret.txt'))).toBeTrue();

    downloadButton().click();
    fixture.detectChanges();

    expect(passwordInput().value).toBe('');
  });
});
