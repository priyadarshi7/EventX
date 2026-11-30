import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { Suspense } from "react";

import { OrderView } from "@/components/order-view";
import { OrderSkeleton } from "@/components/skeletons";

// An order page is personal: keep it out of search engines.
export const metadata: Metadata = { title: "Your booking", robots: { index: false, follow: false } };

type Params = Promise<{ id: string }>;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export default function OrderPage({ params }: { params: Params }) {
  return (
    <Suspense fallback={<OrderSkeleton />}>
      <Content params={params} />
    </Suspense>
  );
}

async function Content({ params }: { params: Params }) {
  const { id } = await params;
  if (!UUID.test(id)) notFound();
  return <OrderView orderId={id} />;
}
