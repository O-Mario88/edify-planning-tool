import { redirect } from 'next/navigation';

import { asReader } from '@/lib/auth';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { MESSAGES_PATH } from '@/lib/messagesInbox';

/** A notice links to its message (message_deep_link_view): the page opens the conversation at that message. */
export default async function MessagePage({ params }: { params: Promise<{ messageId: string }> }) {
  const { messageId } = await params;
  const id = encodeURIComponent(messageId);
  const threadId = await asReader(async (token) => {
    try {
      return (await gatewayJson<{ threadId: string }>(`/api/v1/message-threads/${id}`, token)).threadId;
    } catch (error) {
      if (error instanceof GatewayHttpError && error.status === 403) return '';
      throw error;
    }
  });
  redirect(threadId ? `${MESSAGES_PATH}?thread=${encodeURIComponent(threadId)}#message-${id}` : MESSAGES_PATH);
}
