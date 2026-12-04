import { of } from "rxjs";
import { FileBookmark, TempFile } from "src/common/file-bookmark";
import { FileTrayComponent } from "./file-tray.component";

function tempFile(key: string, name: string = key): TempFile {
  return { fileKey: key, name };
}

describe("FileTrayComponent close on empty", () => {
  let bookmark: FileBookmark;
  let dialog: any;
  let http: any;
  let component: FileTrayComponent;
  let closed: jasmine.Spy;

  beforeEach(() => {
    bookmark = new FileBookmark();
    dialog = {
      open: jasmine.createSpy("open").and.callFake(() => ({
        afterClosed: () => of(true),
      })),
      closeAll: jasmine.createSpy("closeAll"),
    };
    http = { post: jasmine.createSpy("post").and.returnValue(of({})) };
    component = new FileTrayComponent(
      bookmark,
      dialog,
      http,
      { open: () => undefined } as any,
      { trl: () => "msg" } as any
    );
    closed = jasmine.createSpy("closed");
    component.closed.subscribe(closed);
  });

  function openWith(files: any[]) {
    for (let f of files) {
      bookmark.add(f);
    }
    component.ngOnInit();
  }

  it("does not close when opened with an empty tray", () => {
    component.ngOnInit();

    expect(closed).not.toHaveBeenCalled();
  });

  it("closes when clear empties the tray", () => {
    openWith([tempFile("a")]);

    component.clear();

    expect(component.dat.length).toBe(0);
    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("closes when the last item is removed", () => {
    openWith([tempFile("a")]);

    component.removeBookmark("a");

    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("stays open while other items remain", () => {
    openWith([tempFile("a"), tempFile("b")]);

    component.removeBookmark("a");

    expect(closed).not.toHaveBeenCalled();
  });

  it("closes after a successful batch delete", () => {
    openWith([tempFile("a"), tempFile("b")]);

    component.deleteFiles();

    expect(http.post).toHaveBeenCalled();
    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("stays open when batch delete fails", () => {
    http.post.and.returnValue(of({ error: true, msg: "nope" }));
    openWith([tempFile("a")]);

    component.deleteFiles();

    expect(closed).not.toHaveBeenCalled();
    expect(component.dat.length).toBe(1);
  });

  it("closes after a successful move", () => {
    openWith([tempFile("a")]);

    component.moveToDir();

    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("closes after a successful gallery add", () => {
    openWith([tempFile("a", "a.jpg")]);

    component.addToGallery();

    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("keeps bookmarks the gallery did not take", () => {
    openWith([tempFile("a", "a.jpg"), tempFile("b", "b.txt")]);

    component.addToGallery();

    expect(bookmark.has("a")).toBe(false);
    expect(bookmark.has("b")).toBe(true);
    expect(closed).not.toHaveBeenCalled();
    expect(component.dat.length).toBe(1);
  });

  it("closes after a successful virtual folder add", () => {
    openWith([tempFile("a")]);

    component.addToVirtualFolder();

    expect(closed).toHaveBeenCalledTimes(1);
  });
});
