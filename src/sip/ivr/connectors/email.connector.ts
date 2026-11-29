import { sendConnectorEmail, type OutboundEmail } from '@/services/mailer';
import type { ConnectorHandler } from './connector.types';

export const emailConnector: ConnectorHandler<OutboundEmail> = {
  type: 'email',
  send: (config, email) => sendConnectorEmail(config, email),
};
