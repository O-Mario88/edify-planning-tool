import Link from 'next/link';
import type { AnchorHTMLAttributes } from 'react';

import { isFileHref } from '@/lib/fileAddress';

/** A feed's link: a page opens in place, a file is only fetched when it is pressed. */
export default function FeedLink({ href, ...rest }: AnchorHTMLAttributes<HTMLAnchorElement> & { readonly href: string }) {
  return isFileHref(href) ? <a href={href} {...rest} /> : <Link href={href} {...rest} />;
}
