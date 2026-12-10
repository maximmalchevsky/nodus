<script lang="ts">
 import { goto } from '$app/navigation';
 import { page } from '$app/state';
 import { resolveCertificateNamespace, withCertificateNamespaceUrl } from '$lib/api/certificates';
 import CertificateCalendar from '$lib/components/resources/CertificateCalendar.svelte';

 let clusterId = $derived(page.params.id || '');
 let confirmedNamespace = $derived(resolveCertificateNamespace(page.url.searchParams.get('ns')));

 function handleNamespaceChange(nextNamespace: string) {
  const target = withCertificateNamespaceUrl(page.url, nextNamespace);
  const current = page.url.pathname + page.url.search + page.url.hash;
  if (target !== current) {
   void goto(target, { replace: false, reset: false });
  }
 }
</script>

{#key clusterId}
 <CertificateCalendar
  {clusterId}
  namespace={confirmedNamespace}
  onNamespaceChange={handleNamespaceChange}
 />
{/key}
