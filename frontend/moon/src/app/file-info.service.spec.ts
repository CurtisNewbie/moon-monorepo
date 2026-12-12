import {
  HttpClientTestingModule,
  HttpTestingController,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { MatSnackBarModule } from '@angular/material/snack-bar';
import { FileInfoService } from './file-info.service';

const MINT_URL = 'vfm/open/api/file/zip/entry/token';

describe('FileInfoService', () => {
  let service: FileInfoService;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [HttpClientTestingModule, MatSnackBarModule],
    });
    service = TestBed.inject(FileInfoService);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    http.verify();
  });

  it('sends the password with the entry mint when one is given', () => {
    service.mintZipEntryToken('zip-1', 4, 's3cret').subscribe();

    const req = http.expectOne(MINT_URL);
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({
      fileKey: 'zip-1',
      index: 4,
      password: 's3cret',
    });
    req.flush({ error: false, msg: '', data: 'entry-key' });
  });

  it('leaves the password out of the entry mint when none is given', () => {
    service.mintZipEntryToken('zip-1', 4).subscribe();

    const req = http.expectOne(MINT_URL);
    expect(req.request.body).toEqual({ fileKey: 'zip-1', index: 4 });
    req.flush({ error: false, msg: '', data: 'entry-key' });
  });

  it('leaves an empty password out of the entry mint', () => {
    service.mintZipEntryToken('zip-1', 4, '').subscribe();

    const req = http.expectOne(MINT_URL);
    expect(req.request.body.password).toBeUndefined();
    req.flush({ error: false, msg: '', data: 'entry-key' });
  });
});
