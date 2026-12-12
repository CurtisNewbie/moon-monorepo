import { CommonModule } from '@angular/common';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { MatButtonModule } from '@angular/material/button';
import { MAT_DIALOG_DATA, MatDialogRef } from '@angular/material/dialog';
import { MatSnackBar } from '@angular/material/snack-bar';
import { MatTooltipModule } from '@angular/material/tooltip';
import { MatTreeModule } from '@angular/material/tree';
import { NoopAnimationsModule } from '@angular/platform-browser/animations';
import { of, throwError } from 'rxjs';
import {
  ZipTreePreview,
  ZipTreeNode,
  ZIP_TREE_TRUNCATED_BY_DEPTH,
  ZIP_TREE_TRUNCATED_BY_ENTRIES,
} from 'src/common/zip-tree';
import { FileInfoService } from '../file-info.service';
import { I18n } from '../i18n.service';
import { TrlPipe } from '../trl.pipe';
import {
  ZipTreePreviewComponent,
  ZipTreePreviewData,
} from './zip-tree-preview.component';

function folder(name: string, children: ZipTreeNode[] = []): ZipTreeNode {
  return { name, dir: true, children };
}

function file(name: string, size: number, index = 0): ZipTreeNode {
  return { name, dir: false, index, size };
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
  let openSpy: jasmine.Spy;

  beforeEach(() => {
    fileService = {
      mintZipEntryToken: jasmine
        .createSpy('mintZipEntryToken')
        .and.returnValue(of({ error: false, msg: '', data: 'entry-token' })),
    };
    snackBar = { open: jasmine.createSpy('open') };
    openSpy = spyOn(window, 'open').and.stub();

    TestBed.configureTestingModule({
      declarations: [ZipTreePreviewComponent, TrlPipe],
      imports: [
        CommonModule,
        NoopAnimationsModule,
        MatButtonModule,
        MatTooltipModule,
        MatTreeModule,
      ],
      providers: [
        { provide: MatDialogRef, useValue: { close: () => undefined } },
        { provide: MAT_DIALOG_DATA, useFactory: () => dialogData },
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

  function pressKey(row: HTMLElement, key: string): void {
    nodeOf(row).dispatchEvent(new KeyboardEvent('keydown', { key }));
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

  it('mints a key for the selected entry and opens the raw download in a new tab', () => {
    const tab = { location: { href: '' }, close: jasmine.createSpy('close') };
    openSpy.and.returnValue(tab as unknown as Window);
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

    expect(openSpy.calls.first().args).toEqual(['', '_blank']);
    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith('zip-1', 6);
    expect(tab.location.href).toBe('fstore/file/raw?key=token%2F1');
    expect(tab.close).not.toHaveBeenCalled();
  });

  it('shows a refused mint in the snackbar, closes the tab and keeps the selection', () => {
    const tab = { location: { href: '' }, close: jasmine.createSpy('close') };
    openSpy.and.returnValue(tab as unknown as Window);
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
    expect(tab.close).toHaveBeenCalled();
    expect(tab.location.href).toBe('');
    expect(isSelected(rowNamed('readme.txt'))).toBeTrue();
    expect(downloadButton().disabled).toBeFalse();
  });

  it('shows a failed mint request in the snackbar, closes the tab and downloads nothing', () => {
    const tab = { location: { href: '' }, close: jasmine.createSpy('close') };
    openSpy.and.returnValue(tab as unknown as Window);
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
    expect(tab.close).toHaveBeenCalled();
    expect(tab.location.href).toBe('');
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

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith('zip-1', 2);
    expect(isSelected(first)).toBeTrue();
    expect(isSelected(second)).toBeFalse();

    second.click();
    fixture.detectChanges();
    downloadButton().click();

    expect(fileService.mintZipEntryToken).toHaveBeenCalledWith('zip-1', 9);
    expect(isSelected(second)).toBeTrue();
    expect(isSelected(first)).toBeFalse();
  });
});
