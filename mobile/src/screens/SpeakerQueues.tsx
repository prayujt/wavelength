import { useState } from 'react';
import { router } from 'expo-router';
import { SpeakerPicker } from '../components/speaker-picker';
import { Empty, Header, Screen } from '../components/ui';
import { usePageBottomInset } from '../lib/layout';
import { useSession } from '../lib/session';

export function SpeakerQueuesScreen() {
  const { preview } = useSession();
  const bottom = usePageBottomInset();
  const [sending, setSending] = useState(false);
  return (
    <Screen scroll={false}>
      <Header back={!sending} title="Speaker queues" />
      {preview ? (
        <Empty
          title="Connect to use speaker queues"
          text="Speaker queues aren't available in preview."
        />
      ) : (
        <SpeakerPicker
          intent={{ action: 'manage' }}
          bottom={bottom}
          onSending={setSending}
          onDone={() => router.back()}
        />
      )}
    </Screen>
  );
}
