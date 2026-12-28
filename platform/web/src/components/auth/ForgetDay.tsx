'use client';

/** On the sign-in page nobody is signed in, so no plan stays on the device. */
import { useEffect } from 'react';

import { forgetDay } from '@/lib/myDay';

export function ForgetDay() {
  useEffect(forgetDay, []);
  return null;
}
