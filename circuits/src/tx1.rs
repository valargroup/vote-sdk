//! Canonical signature digest for the synthetic Ironwood delegation transaction.
//!
//! The chain receives only versioned transaction effecting data. It does not
//! receive or reconstruct a PCZT. Both versions fix the rest of the transaction
//! profile to V6/NU6.3 with no transparent, Sapling, or Orchard bundles and one
//! single-action Ironwood bundle spending a 1-zatoshi note. The version fixes
//! what the action pays the voting hotkey, and so the value balance:
//!
//! | Version | Hotkey output | Value balance |
//! | --- | --- | --- |
//! | 1 | 0 zatoshi | 1 |
//! | 2 | 1 zatoshi | 0 |
//!
//! Wallets moved to version 2 because Ledger's Zcash app hides zero-value
//! outputs and won't sign a TX1 with nothing to show. Version 1 stays valid for
//! delegations wallets signed before that.

use std::{fmt, io::Cursor};

#[cfg(feature = "upstream")]
use lrz_protocol as zcash_protocol;
use nonempty::NonEmpty;
use voting_crypto_deps::orchard::{
    bundle::{Bundle, BundleVersion, EffectsOnly, Flags, TxVersion as OrchardTxVersion},
    Anchor,
};
use voting_crypto_deps::zcash_primitives::transaction::{
    self,
    components::orchard::read_action_without_auth,
    txid::{to_txid, TxIdDigester},
    TransactionDigest, TxVersion,
};
use zcash_protocol::{
    consensus::{BlockHeight, BranchId},
    value::ZatBalance,
};

/// Version byte for the current delegation TX1 effects encoding.
pub const EFFECTS_VERSION: u8 = 2;
/// Version byte of the earlier encoding, whose hotkey output pays 0 zatoshi.
pub const ZERO_OUTPUT_EFFECTS_VERSION: u8 = 1;
/// Number of Ironwood actions in the fixed delegation transaction.
pub const ACTION_COUNT: usize = 1;
/// Length of one Ironwood action's effecting data.
pub const ACTION_EFFECTS_LEN: usize = 820;
/// Length of the complete versioned delegation TX1 effects payload.
pub const EFFECTS_LEN: usize = 1 + ACTION_COUNT * ACTION_EFFECTS_LEN;

const BUNDLE_FLAGS: u8 = 0x07;

/// An invalid delegation TX1 effects payload.
#[derive(Debug)]
pub enum Error {
    InvalidLength { actual: usize },
    UnsupportedVersion { actual: u8 },
    InvalidAction { index: usize, message: String },
    InvalidBundle(String),
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::InvalidLength { actual } => {
                write!(f, "tx1 effects must be {EFFECTS_LEN} bytes, got {actual}")
            }
            Error::UnsupportedVersion { actual } => write!(
                f,
                "unsupported tx1 effects version: expected {EFFECTS_VERSION} or \
                 {ZERO_OUTPUT_EFFECTS_VERSION}, got {actual}"
            ),
            Error::InvalidAction { index, message } => {
                write!(f, "invalid Ironwood action {index}: {message}")
            }
            Error::InvalidBundle(message) => write!(f, "invalid Ironwood bundle: {message}"),
        }
    }
}

impl std::error::Error for Error {}

/// Returns the Ironwood value balance that an effects version fixes: the
/// 1-zatoshi spend less what the action pays the voting hotkey.
fn value_balance_zat(version: u8) -> Result<i64, Error> {
    match version {
        EFFECTS_VERSION => Ok(0),
        ZERO_OUTPUT_EFFECTS_VERSION => Ok(1),
        actual => Err(Error::UnsupportedVersion { actual }),
    }
}

/// Computes the ZIP-244/ZIP-229 shielded signature digest for delegation TX1.
///
/// For a transaction without transparent inputs, the shielded signature digest
/// is identical to the transaction-ID digest. The V6 digest excludes shielded
/// anchors, proofs, and signatures, so the versioned effecting data is complete.
pub fn sighash(effects: &[u8]) -> Result<[u8; 32], Error> {
    if effects.len() != EFFECTS_LEN {
        return Err(Error::InvalidLength {
            actual: effects.len(),
        });
    }
    let value_balance = value_balance_zat(effects[0])?;

    let actions = (0..ACTION_COUNT)
        .map(|index| {
            let start = 1 + index * ACTION_EFFECTS_LEN;
            let end = start + ACTION_EFFECTS_LEN;
            read_action_without_auth(Cursor::new(&effects[start..end])).map_err(|err| {
                Error::InvalidAction {
                    index,
                    message: err.to_string(),
                }
            })
        })
        .collect::<Result<Vec<_>, _>>()?;

    let bundle_version = BundleVersion::ironwood_v3();
    let flags = Flags::from_byte(BUNDLE_FLAGS, bundle_version)
        .expect("the fixed Ironwood V3 flag byte is valid");
    let anchor = Option::from(Anchor::from_bytes([0; 32]))
        .expect("zero is a canonical Pallas base field element");
    let effects_bundle = Bundle::from_parts(
        NonEmpty::from_vec(actions).expect("the fixed action count is nonzero"),
        flags,
        ZatBalance::from_i64(value_balance).expect("the fixed Ironwood value balance is in range"),
        anchor,
        EffectsOnly,
        bundle_version,
    )
    .map_err(|err| Error::InvalidBundle(err.to_string()))?;

    let digester = TxIdDigester;
    let header_digest = <TxIdDigester as TransactionDigest<transaction::Authorized>>::digest_header(
        &digester,
        TxVersion::V6,
        BranchId::Nu6_3.into(),
        0,
        BlockHeight::from_u32(0),
    );
    let ironwood_digest = effects_bundle
        .commitment(OrchardTxVersion::V6)
        .map_err(|err| Error::InvalidBundle(err.to_string()))?
        .0;
    #[cfg(feature = "zakura")]
    let digests = transaction::TxDigests {
        v7_digests: None,
        header_digest,
        transparent_digests: None,
        sapling_digest: None,
        orchard_digest: None,
        ironwood_digest: Some(ironwood_digest),
    };

    #[cfg(feature = "zakura")]
    let txid = to_txid(TxVersion::V6, BranchId::Nu6_3, &digests);
    #[cfg(feature = "upstream")]
    let txid = {
        let digests = <TxIdDigester as TransactionDigest<transaction::Authorized>>::combine(
            &digester,
            header_digest,
            None,
            None,
            None,
            Some(ironwood_digest),
        );
        to_txid(TxVersion::V6, BranchId::Nu6_3, &digests)
            .ok_or_else(|| Error::InvalidBundle("missing V6 transaction digest".into()))?
    };
    Ok(txid.into())
}

#[cfg(test)]
mod tests {
    use base64::{engine::general_purpose::STANDARD as BASE64_STANDARD, Engine as _};
    use serde::Deserialize;

    use super::*;

    #[derive(Deserialize)]
    struct Fixture {
        format: String,
        transaction_version: u32,
        consensus_branch_id: String,
        lock_time: u32,
        expiry_height: u32,
        bundle_version: u32,
        bundle_flags: u8,
        value_balance_zat: i64,
        action_count: usize,
        tx1_effects: String,
        sighash: String,
    }

    /// Wallet-signed fixtures for each supported effects version, with the
    /// value balance that version fixes.
    fn fixtures() -> [(Fixture, u8, i64); 2] {
        let parse = |json| serde_json::from_str(json).expect("fixture is valid JSON");
        [
            (
                parse(include_str!(
                    "../../testutil/testdata/delegation_tx1_effects_v1.json"
                )),
                ZERO_OUTPUT_EFFECTS_VERSION,
                1,
            ),
            (
                parse(include_str!(
                    "../../testutil/testdata/delegation_tx1_effects_v2.json"
                )),
                EFFECTS_VERSION,
                0,
            ),
        ]
    }

    #[test]
    fn matches_the_wallet_fixtures() {
        for (fixture, version, value_balance) in fixtures() {
            assert_matches_fixture(fixture, version, value_balance);
        }
    }

    fn assert_matches_fixture(fixture: Fixture, version: u8, value_balance: i64) {
        assert_eq!(fixture.format, format!("ironwood_tx1_effects_v{version}"));
        assert_eq!(fixture.transaction_version, 6);
        assert_eq!(fixture.consensus_branch_id, "37a5165b");
        assert_eq!(fixture.lock_time, 0);
        assert_eq!(fixture.expiry_height, 0);
        assert_eq!(fixture.bundle_version, 3);
        assert_eq!(fixture.bundle_flags, BUNDLE_FLAGS);
        assert_eq!(fixture.value_balance_zat, value_balance);
        assert_eq!(fixture.action_count, ACTION_COUNT);

        let effects = BASE64_STANDARD
            .decode(fixture.tx1_effects)
            .expect("fixture effects are base64");
        assert_eq!(effects[0], version);
        let expected: [u8; 32] = BASE64_STANDARD
            .decode(fixture.sighash)
            .expect("fixture sighash is base64")
            .try_into()
            .expect("fixture sighash is 32 bytes");

        assert_eq!(sighash(&effects).unwrap(), expected);

        // The other version's value balance gives another digest, so a
        // signature never verifies under the wrong version.
        let mut relabeled = effects;
        relabeled[0] = if version == EFFECTS_VERSION {
            ZERO_OUTPUT_EFFECTS_VERSION
        } else {
            EFFECTS_VERSION
        };
        assert_ne!(sighash(&relabeled).unwrap(), expected);
    }

    #[test]
    fn rejects_invalid_framing_and_action_encodings() {
        let [_, (fixture, _, _)] = fixtures();
        let effects = BASE64_STANDARD.decode(fixture.tx1_effects).unwrap();

        assert!(matches!(
            sighash(&effects[..effects.len() - 1]),
            Err(Error::InvalidLength { .. })
        ));

        for version in [0, EFFECTS_VERSION + 1] {
            let mut unsupported = effects.clone();
            unsupported[0] = version;
            assert!(matches!(
                sighash(&unsupported),
                Err(Error::UnsupportedVersion { .. })
            ));
        }

        let mut invalid_rk = effects;
        invalid_rk[1 + 64..1 + 96].fill(0);
        assert!(matches!(
            sighash(&invalid_rk),
            Err(Error::InvalidAction { index: 0, .. })
        ));
    }
}
