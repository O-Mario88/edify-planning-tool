/**
 * The pages of one paper form, photographed or chosen: which photos are
 * redrawn as a JPEG before they are sent (phones take HEIC and WebP photos and
 * very large ones, and the gateway joins JPEG, PNG and PDF pages), at what
 * size, and the field's value as pages are added and taken away.
 */

/** How many pages one form takes (internal/formpdf.MaxPages). */
export const MAX_PAGES = 20;
export const PAGE_ACCEPT = 'image/*,.pdf,application/pdf';

const LONG_SIDE = 2000;
const LARGE = 1024 * 1024;
const JPEG_QUALITY = 0.85;

export interface FormPage {
  readonly key: string;
  readonly name: string;
  /** The kept file's id once it has been sent. */
  readonly staged: string;
  readonly error: string;
}

/** Whether a chosen file is sent redrawn as a JPEG. */
export function needsRedraw(file: { readonly type: string; readonly size: number; readonly name: string }): boolean {
  const photo = file.type.startsWith('image/') || /\.(hei[cf]|webp)$/i.test(file.name);
  if (!photo) return false;
  return file.size > LARGE || !(file.type === 'image/jpeg' || file.type === 'image/png');
}

/** A photo's size once its long side is at most 2000 pixels. */
export function fitWithin(width: number, height: number, longest: number = LONG_SIDE): { width: number; height: number } {
  const scale = Math.min(1, longest / Math.max(width, height, 1));
  return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) };
}

export function jpegName(name: string): string {
  return `${name.replace(/\.[^./\\]+$/, '') || 'photo'}.jpg`;
}

/** What the drawer sends: the kept files' ids in page order. Empty while a page is still being sent. */
export function pagesValue(pages: readonly FormPage[]): string {
  const good = pages.filter((page) => !page.error);
  return good.every((page) => page.staged) ? good.map((page) => page.staged).join(',') : '';
}

/** A photo as a JPEG on white, turned the way its camera meant; the file itself when the browser cannot read it. */
export async function asJpeg(file: File): Promise<File> {
  if (!needsRedraw(file)) return file;
  try {
    const picture = await createImageBitmap(file, { imageOrientation: 'from-image' });
    const { width, height } = fitWithin(picture.width, picture.height);
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const paper = canvas.getContext('2d');
    if (!paper) return file;
    paper.fillStyle = '#fff';
    paper.fillRect(0, 0, width, height);
    paper.drawImage(picture, 0, 0, width, height);
    picture.close();
    const blob = await new Promise<Blob | null>((done) => canvas.toBlob(done, 'image/jpeg', JPEG_QUALITY));
    return blob ? new File([blob], jpegName(file.name), { type: 'image/jpeg' }) : file;
  } catch {
    return file;
  }
}
