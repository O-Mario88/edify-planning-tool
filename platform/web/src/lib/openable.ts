import { NavigationService } from '@/gen/edify/screens/v1/navigation_pb';

import { asReader } from './auth';
import { gatewayClient, isUnavailable } from './gateway';

/**
 * Which of a page's own links the reader's role opens, for a page drawn from
 * the web app's own components: a link that would only be refused is not
 * drawn (docs/migration/191). The page a link opens still decides for itself.
 */
export async function openable(links: readonly string[]): Promise<readonly string[]> {
  return asReader(async (token) => {
    try {
      return (
        await gatewayClient(NavigationService, token).getOpenable({
          links: [...links],
        })
      ).open;
    } catch (error) {
      if (isUnavailable(error)) return links;
      throw error;
    }
  });
}
